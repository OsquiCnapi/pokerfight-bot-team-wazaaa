package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aicspucp/pokerfight-arena-participantes/pkg/botsdk"

	"github.com/OsquiCnapi/pokerfight-bot-team-wazaaa/estrategia"
)

// plazoMaximo es el techo de tiempo por decisión. El de Chipzen es de 5 s por
// jugada (o 30 s en las partidas casuales); con 2 s sobra y queda margen para
// la red.
const plazoMaximo = 2 * time.Second

// intentosPartida es cuántas veces se vuelve a conectar una partida cortada. El
// servidor da 30 s de gracia y admite 3 reconexiones por partida.
const intentosPartida = 3

const nombreCliente = "el-tiburon-wazaaa"
const versionCliente = "1.0.0"

// bot es el programa completo: la estrategia más lo necesario para hablar con
// Chipzen.
type bot struct {
	cerebro *estrategia.Cerebro
	aviso   *log.Logger
	token   string
	base    string // Por ejemplo wss://chipzen.ai

	// El cerebro guarda una sola mano en curso: las partidas se juegan de a una.
	mu sync.Mutex

	// Partidas ganadas y perdidas desde que arrancó el programa.
	ganadas, perdidas int
}

// finPartida es el match_end de una partida jugada hasta el final.
type finPartida struct {
	Reason  string `json:"reason"`
	Results []struct {
		Seat       int               `json:"seat"`
		NetChips   int64             `json:"net_chips"`
		BotErrors  []json.RawMessage `json:"bot_errors"`
		Latencias  []float64         `json:"decision_latency_samples_ms"`
		FinalStack int64             `json:"final_stack"`
	} `json:"results"`
	TotalHands     int `json:"total_hands_played"`
	FinishingOrder []struct {
		Place int `json:"place"`
		Seat  int `json:"seat"`
	} `json:"finishing_order"`
	TerminalStatus string `json:"terminal_status"`
	ForfeitSeat    *int   `json:"forfeit_seat"`
	SafetyLimit    bool   `json:"safety_limit_reached"`
}

// resumir escribe cómo terminó la partida: si se ganó, en cuántas manos, con
// cuántos errores y con qué latencia.
func (b *bot) resumir(matchID string, m *mesa, datos []byte) {
	var fin finPartida
	if json.Unmarshal(datos, &fin) != nil || m == nil || len(fin.FinishingOrder) == 0 {
		b.aviso.Printf("partida %s: terminó sin resultado (%s %s)", matchID, fin.Reason, fin.TerminalStatus)
		return
	}
	resultado := "PERDIDA"
	for _, f := range fin.FinishingOrder {
		if f.Seat == m.miSilla && f.Place == 1 {
			resultado = "GANADA"
		}
	}
	if resultado == "GANADA" {
		b.ganadas++
	} else {
		b.perdidas++
	}

	detalle := ""
	for _, r := range fin.Results {
		if r.Seat != m.miSilla {
			continue
		}
		detalle = fmt.Sprintf(", %+d fichas, %d errores", r.NetChips, len(r.BotErrors))
		if n := len(r.Latencias); n > 0 {
			orden := slices.Clone(r.Latencias)
			slices.Sort(orden)
			detalle += fmt.Sprintf(", latencia mediana %.0f ms y máxima %.0f ms", orden[n/2], orden[n-1])
		}
	}
	switch {
	case fin.ForfeitSeat != nil && *fin.ForfeitSeat == m.miSilla:
		detalle += " (perdida por no responder)"
	case fin.ForfeitSeat != nil:
		detalle += " (el rival dejó de responder)"
	case fin.SafetyLimit:
		detalle += " (se llegó al tope de manos)"
	}
	b.aviso.Printf("partida %s: %s en %d manos%s", matchID, resultado, fin.TotalHands, detalle)
	b.aviso.Printf("sesión: %d ganadas, %d perdidas", b.ganadas, b.perdidas)
}

// avisoMatched es el aviso del lobby de que hay una partida para este bot.
type avisoMatched struct {
	MatchID       string `json:"match_id"`
	ParticipantID string `json:"participant_id"`
	GatewayWSURL  string `json:"gateway_ws_url"`
	Rated         bool   `json:"rated"`
	Resume        bool   `json:"resume"`
}

// jugar juega una partida completa, reconectando si la conexión se corta.
func (b *bot) jugar(ctx context.Context, av avisoMatched) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	var m *mesa
	url := b.base + av.GatewayWSURL
	var err error
	for intento := 0; intento <= intentosPartida; intento++ {
		var terminada bool
		terminada, err = b.sesion(ctx, url, av.MatchID, &m)
		if terminada || ctx.Err() != nil {
			return err
		}
		b.aviso.Printf("partida %s: conexión cortada (%v); reintento en 1 s", av.MatchID, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("partida %s: sin conexión tras %d reintentos: %w", av.MatchID, intentosPartida, err)
}

// sesion es una conexión al gateway de la partida. Devuelve terminada=true si
// la partida acabó (o si no tiene sentido reintentar).
func (b *bot) sesion(ctx context.Context, url, matchID string, m **mesa) (terminada bool, err error) {
	conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader:   http.Header{"User-Agent": {nombreCliente + "/" + versionCliente}},
		Subprotocols: []string{"chipzen-bot-token", b.token},
	})
	if err != nil {
		// Un 403 en este punto es una negativa del servidor: no se reintenta.
		return resp != nil && resp.StatusCode == http.StatusForbidden, fmt.Errorf("no se pudo conectar a la partida: %w", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)

	enviar := func(v any) error {
		datos, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return conn.Write(ctx, websocket.MessageText, datos)
	}

	if err := enviar(map[string]any{"type": "authenticate", "match_id": matchID, "token": b.token}); err != nil {
		return false, err
	}

	var ultimoTurno string
	for {
		_, datos, err := conn.Read(ctx)
		if err != nil {
			switch websocket.CloseStatus(err) {
			case websocket.StatusNormalClosure, 4005:
				return true, nil
			case 4001:
				return true, fmt.Errorf("la partida rechazó el token: %w", err)
			}
			return false, err
		}

		var s sobre
		if err := json.Unmarshal(datos, &s); err != nil {
			continue
		}

		switch s.Type {
		case "hello":
			enviar(map[string]any{
				"type": "hello", "match_id": matchID, "supported_versions": []string{"1.0"},
				"client_name": nombreCliente, "client_version": versionCliente,
			})

		case "ping":
			enviar(map[string]any{"type": "pong", "match_id": matchID})

		case "match_start":
			nueva, err := nuevaMesa(matchID, s)
			if err != nil {
				return true, err
			}
			*m = nueva
			b.aviso.Printf("partida %s: empieza, soy %s en la silla %d (%d jugadores, ciegas %d/%d)",
				matchID, nueva.ids[nueva.miSilla], nueva.miSilla, nueva.cfg.NumPlayers, nueva.cfg.SmallBlind, nueva.cfg.BigBlind)

		case "round_start":
			if *m == nil {
				continue // Sin match_start no hay forma de saber quién es quién.
			}
			var r estadoRonda
			if json.Unmarshal(s.State, &r) != nil {
				continue
			}
			estado := (*m).estadoInicio(r)
			mano, _ := parseMano(r.YourHoleCards)
			b.protegido("inicio de mano", func() { b.cerebro.ManoInicio(estado, mano) })

		case "phase_change":
			var f cambioFase
			if *m != nil && json.Unmarshal(s.State, &f) == nil {
				(*m).tablero = parseCartas(f.Board)
			}

		case "turn_request":
			var t estadoTurno
			if err := json.Unmarshal(s.State, &t); err != nil {
				enviar(b.turnoSeguro(matchID, s))
				continue
			}
			ultimoTurno = s.RequestID
			if *m == nil {
				// La partida se retomó sin match_start (por ejemplo tras reiniciar
				// el programa): se arma lo mínimo para seguir jugando.
				*m = mesaDeEmergencia(matchID, s, t)
			}
			enviar(b.turnoDe(*m, matchID, s, t))

		case "round_result":
			var r resultadoRonda
			if *m != nil && json.Unmarshal(s.Result, &r) == nil {
				final, resultado := (*m).finDeMano(r)
				b.protegido("fin de mano", func() {
					b.cerebro.EstadoActualizado(final)
					b.cerebro.ManoFin(resultado)
				})
				if r.HandNumber%25 == 0 {
					b.aviso.Printf("partida %s: van %d manos (ciegas %d/%d)", matchID, r.HandNumber, (*m).cc, (*m).cg)
				}
			}

		case "action_rejected":
			id := s.RequestID
			if id == "" {
				id = ultimoTurno
			}
			valid := s.ValidActions
			r := segura(valid)
			b.aviso.Printf("partida %s: la mesa rechazó una acción; juego %s", matchID, r.Accion)
			enviar(map[string]any{"type": "turn_action", "match_id": matchID, "request_id": id, "action": r.Accion, "params": r.params()})

		case "action_timeout":
			b.aviso.Printf("partida %s: se acabó el tiempo en un turno", matchID)

		case "error":
			b.aviso.Printf("partida %s: error del servidor %s: %s", matchID, string(s.Code), s.Message)

		case "match_end":
			b.resumir(matchID, *m, datos)
			return true, nil
		}
	}
}

// turnoDe decide la jugada de un turno y la deja en el formato de Chipzen.
func (b *bot) turnoDe(m *mesa, matchID string, s sobre, t estadoTurno) map[string]any {
	turno, err := m.turno(s, t)
	if err != nil {
		b.aviso.Printf("partida %s: no se pudo leer el turno (%v): juego la acción segura", matchID, err)
		return b.turnoSeguro(matchID, s)
	}
	r := aChipzen(b.decidir(turno), t, s.ValidActions)
	return map[string]any{"type": "turn_action", "match_id": matchID, "request_id": s.RequestID, "action": r.Accion, "params": r.params()}
}

func (b *bot) turnoSeguro(matchID string, s sobre) map[string]any {
	r := segura(s.ValidActions)
	return map[string]any{"type": "turn_action", "match_id": matchID, "request_id": s.RequestID, "action": r.Accion, "params": r.params()}
}

// decidir pide la jugada a la estrategia con un vigilante de tiempo: si tarda
// demasiado o falla, juega pasar o retirarse.
func (b *bot) decidir(t botsdk.Turno) botsdk.Accion {
	plazo := plazoMaximo
	if t.Timeout > 0 && t.Timeout/2 < plazo {
		plazo = t.Timeout / 2
	}
	respuesta := make(chan botsdk.Accion, 1)
	go func() {
		defer func() {
			if falla := recover(); falla != nil {
				b.aviso.Printf("la estrategia falló (%v): juego la acción segura", falla)
				respuesta <- estrategia.Segura(t)
			}
		}()
		respuesta <- b.cerebro.Decidir(context.Background(), t)
	}()
	select {
	case accion := <-respuesta:
		return accion
	case <-time.After(plazo):
		b.aviso.Printf("la decisión pasó de %s: juego la acción segura", plazo)
		return estrategia.Segura(t)
	}
}

// protegido ejecuta algo que no puede tirar la conexión si falla.
func (b *bot) protegido(que string, f func()) {
	defer func() {
		if falla := recover(); falla != nil {
			b.aviso.Printf("fallo en %s: %v", que, falla)
		}
	}()
	f()
}

// mesaDeEmergencia arma una mesa mínima de dos jugadores cuando se retoma una
// partida sin haber visto match_start. Las ciegas se sacan del historial.
func mesaDeEmergencia(matchID string, s sobre, t estadoTurno) *mesa {
	mi := 0
	if s.Seat >= 0 {
		mi = s.Seat
	}
	cfg := configJuego{NumPlayers: len(t.OpponentStacks) + 1}
	for _, e := range t.ActionHistory {
		switch e.Action {
		case "post_small_blind":
			cfg.SmallBlind = e.Amount
		case "post_big_blind":
			cfg.BigBlind = e.Amount
		}
	}
	m := &mesa{matchID: matchID, cfg: cfg, miSilla: mi, ids: map[int]string{},
		cc: cfg.SmallBlind, cg: cfg.BigBlind}
	for silla := 0; silla < cfg.NumPlayers; silla++ {
		m.ids[silla] = fmt.Sprintf("rival-%d", silla)
	}
	m.ids[mi] = "yo"
	return m
}

var errFatal = errors.New("error fatal")
