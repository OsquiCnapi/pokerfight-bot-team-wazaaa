package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/OsquiCnapi/pokerfight-bot-team-wazaaa/estrategia"
)

// servidorFalso imita el lado de Chipzen de una partida: hace el saludo, reparte
// una mano, pide una jugada, comprueba que la respuesta sea legal y cierra.
func servidorFalso(t *testing.T, respuestas chan<- map[string]any, tokenVisto chan<- []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/ws/external/bot/") {
			lobbyFalso(t, w, r)
			return
		}
		tokenVisto <- r.Header.Values("Sec-WebSocket-Protocol")
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"chipzen-bot-token"}})
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer conn.CloseNow()
		ctx, cancelar := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancelar()

		leer := func() map[string]any {
			_, datos, err := conn.Read(ctx)
			if err != nil {
				t.Errorf("servidor: lectura: %v", err)
				return nil
			}
			var m map[string]any
			json.Unmarshal(datos, &m)
			return m
		}
		enviar := func(texto string) {
			if err := conn.Write(ctx, websocket.MessageText, []byte(texto)); err != nil {
				t.Errorf("servidor: escritura: %v", err)
			}
		}

		if m := leer(); m == nil || m["type"] != "authenticate" {
			t.Errorf("el primer mensaje debía ser authenticate: %v", m)
			return
		}
		enviar(`{"type":"hello","match_id":"a1b2c3d4-e5f6-7890-abcd-ef1234567890","seq":1,"selected_version":"1.0","game_type":"poker"}`)
		if m := leer(); m == nil || m["type"] != "hello" {
			t.Errorf("faltó el hello del cliente: %v", m)
		}
		enviar(matchStartDelEjemplo)
		enviar(`{"type":"round_start","round_id":"r_1","round_number":1,"state":` + rondaDelEjemplo + `}`)
		enviar(turnoDelEjemplo)

		respuesta := leer()
		respuestas <- respuesta

		enviar(`{"type":"turn_result","seat":1,"details":{"action":"fold","amount":0,"pot":40,"stacks":[970,990],"is_timeout":false}}`)
		enviar(`{"type":"round_result","result":{"hand_number":1,"winner_seats":[0],"pot":40,
			"payouts":[{"seat":0,"amount":40}],"showdown":[],
			"action_history":[
			 {"seat":0,"action":"post_small_blind","amount":5,"phase":"preflop","is_timeout":false},
			 {"seat":1,"action":"post_big_blind","amount":10,"phase":"preflop","is_timeout":false},
			 {"seat":0,"action":"raise","amount":30,"phase":"preflop","is_timeout":false},
			 {"seat":1,"action":"fold","amount":0,"phase":"preflop","is_timeout":false}],
			"stacks":[1010,990]}}`)
		enviar(`{"type":"match_end","reason":"complete","results":[
			 {"seat":0,"name":"Bot A","net_chips":10,"hands_won":1,"final_stack":1010},
			 {"seat":1,"name":"Bot B","net_chips":-10,"hands_won":0,"final_stack":990,"bot_errors":[],"decision_latency_samples_ms":[3.2,4.0,2.9]}],
			"total_hands_played":1,"mode":"elimination",
			"finishing_order":[{"place":1,"seat":0,"name":"Bot A"},{"place":2,"seat":1,"name":"Bot B"}],
			"terminal_status":"completed"}`)
		conn.Close(websocket.StatusNormalClosure, "")
	}))
}

func TestPartidaCompletaContraServidorFalso(t *testing.T) {
	respuestas := make(chan map[string]any, 1)
	subprotocolos := make(chan []string, 1)
	srv := servidorFalso(t, respuestas, subprotocolos)
	defer srv.Close()

	var registro strings.Builder
	b := &bot{
		cerebro: estrategia.Nuevo(1),
		aviso:   log.New(io.MultiWriter(&registro), "", 0),
		token:   "cz_extbot_TOKEN_DE_PRUEBA",
	}

	ctx, cancelar := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelar()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/external/match/m/p"
	var m *mesa
	terminada, err := b.sesion(ctx, url, "a1b2c3d4-e5f6-7890-abcd-ef1234567890", &m)
	if err != nil || !terminada {
		t.Fatalf("la partida debía terminar bien: terminada=%v err=%v\nlog:\n%s", terminada, err, registro.String())
	}

	// El token viaja en el encabezado de subprotocolos, no en la URL.
	if visto := strings.Join(<-subprotocolos, ","); !strings.Contains(visto, "chipzen-bot-token") || !strings.Contains(visto, "cz_extbot_TOKEN_DE_PRUEBA") {
		t.Errorf("Sec-WebSocket-Protocol = %q", visto)
	}

	r := <-respuestas
	if r["type"] != "turn_action" || r["request_id"] != "req_2b3c4d5e6f7a" {
		t.Fatalf("respuesta mal armada: %v", r)
	}
	accion, _ := r["action"].(string)
	if !slices.Contains([]string{"fold", "call", "raise"}, accion) {
		t.Errorf("acción ilegal: %q", accion)
	}
	if accion == "raise" {
		params, _ := r["params"].(map[string]any)
		monto, _ := params["amount"].(float64)
		if monto < 50 || monto > 1000 {
			t.Errorf("raise fuera de rango: %v", monto)
		}
	}
	// El resumen dice quién ganó (el ejemplo lo gana el rival, silla 0).
	if !strings.Contains(registro.String(), "PERDIDA en 1 manos, -10 fichas, 0 errores, latencia mediana 3 ms") ||
		!strings.Contains(registro.String(), "sesión: 0 ganadas, 1 perdidas") {
		t.Errorf("falta el resumen de la partida en el log:\n%s", registro.String())
	}
	if strings.Contains(registro.String(), "cz_extbot_") {
		t.Errorf("el token apareció en el log:\n%s", registro.String())
	}
}

// lobbyFalso imita el lobby: saluda, hace un ping y avisa de una partida.
func lobbyFalso(t *testing.T, w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		t.Errorf("lobby accept: %v", err)
		return
	}
	defer conn.CloseNow()
	ctx, cancelar := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancelar()

	_, datos, err := conn.Read(ctx)
	if err != nil || !strings.Contains(string(datos), `"authenticate"`) {
		t.Errorf("lobby: faltó authenticate: %s %v", datos, err)
		return
	}
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","match_id":"bot","seq":1,"endpoint":"lobby","selected_version":"1.0"}`))
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"ping"}`))
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"matched","match_id":"a1b2c3d4-e5f6-7890-abcd-ef1234567890","participant_id":"p_def456","gateway_ws_url":"/ws/external/match/a1b2c3d4/p_def456","rated":true}`))
	// Se queda abierto hasta que el bot cierre.
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
	}
}

func TestLobbyAvisaYElBotJuegaLaPartida(t *testing.T) {
	respuestas := make(chan map[string]any, 1)
	srv := servidorFalso(t, respuestas, make(chan []string, 1))
	defer srv.Close()

	b := &bot{
		cerebro: estrategia.Nuevo(1),
		aviso:   log.New(io.Discard, "", 0),
		token:   "cz_extbot_TOKEN_DE_PRUEBA",
		base:    "ws" + strings.TrimPrefix(srv.URL, "http"),
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelar()

	hecho := make(chan error, 1)
	go func() { hecho <- b.correr(ctx, cancelar, "bot-uuid", 1) }()

	select {
	case r := <-respuestas:
		if r["type"] != "turn_action" {
			t.Errorf("respuesta inesperada: %v", r)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("el bot no jugó la partida que le avisó el lobby")
	}
	select {
	case err := <-hecho:
		if err != nil {
			t.Errorf("correr terminó con error: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("con -max-matches 1 el bot debía terminar tras la partida")
	}
}
