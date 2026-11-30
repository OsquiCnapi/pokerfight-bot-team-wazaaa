package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/aicspucp/pokerfight-arena-participantes/pkg/botsdk"
)

// Traducción entre el protocolo de Chipzen y los tipos del SDK de PokerFight.
//
// La estrategia (paquete estrategia) solo conoce botsdk.Turno y compañía. Este
// archivo convierte lo que manda Chipzen a esos tipos y la acción elegida de
// vuelta al formato de Chipzen. No toca la red, para poder probarse aparte.

// --- Mensajes de Chipzen (solo los campos que se usan) ---------------------

// sobre es el contenedor común de los mensajes de la partida.
type sobre struct {
	Type          string          `json:"type"`
	MatchID       string          `json:"match_id"`
	RequestID     string          `json:"request_id"`
	Seat          int             `json:"seat"`
	TimeoutMs     int             `json:"timeout_ms"`
	TurnTimeoutMs int             `json:"turn_timeout_ms"`
	ValidActions  []string        `json:"valid_actions"`
	State         json.RawMessage `json:"state"`
	Result        json.RawMessage `json:"result"`
	Seats         []asiento       `json:"seats"`
	GameConfig    *configJuego    `json:"game_config"`
	YourSeat      *int            `json:"your_seat"`
	Reason        string          `json:"reason"`
	Code          json.RawMessage `json:"code"`
	Message       string          `json:"message"`
}

type asiento struct {
	Seat          int    `json:"seat"`
	DisplayName   string `json:"display_name"`
	ParticipantID string `json:"participant_id"`
	IsSelf        bool   `json:"is_self"`
}

type configJuego struct {
	StartingStack int64 `json:"starting_stack"`
	SmallBlind    int64 `json:"small_blind"`
	BigBlind      int64 `json:"big_blind"`
	Ante          int64 `json:"ante"`
	NumPlayers    int   `json:"num_players"`
}

type entradaHistorial struct {
	Seat      int    `json:"seat"`
	Action    string `json:"action"`
	Amount    int64  `json:"amount"`
	Phase     string `json:"phase"`
	IsTimeout bool   `json:"is_timeout"`
}

type estadoRonda struct {
	HandNumber      int64    `json:"hand_number"`
	DealerSeat      int      `json:"dealer_seat"`
	YourHoleCards   []string `json:"your_hole_cards"`
	Pot             int64    `json:"pot"`
	PostBlindStacks []int64  `json:"post_blind_stacks"`
	Stacks          []int64  `json:"stacks"`
}

type estadoTurno struct {
	HandNumber     int64              `json:"hand_number"`
	Phase          string             `json:"phase"`
	Board          []string           `json:"board"`
	YourHoleCards  []string           `json:"your_hole_cards"`
	Pot            int64              `json:"pot"`
	YourStack      int64              `json:"your_stack"`
	OpponentStacks []int64            `json:"opponent_stacks"`
	ToCall         int64              `json:"to_call"`
	MinRaise       int64              `json:"min_raise"`
	MaxRaise       int64              `json:"max_raise"`
	ActionHistory  []entradaHistorial `json:"action_history"`
}

type cambioFase struct {
	Phase string   `json:"phase"`
	Board []string `json:"board"`
}

type resultadoRonda struct {
	HandNumber int64 `json:"hand_number"`
	Payouts    []struct {
		Seat   int   `json:"seat"`
		Amount int64 `json:"amount"`
	} `json:"payouts"`
	Showdown []struct {
		Seat      int      `json:"seat"`
		HoleCards []string `json:"hole_cards"`
		HandRank  string   `json:"hand_rank"`
	} `json:"showdown"`
	ActionHistory []entradaHistorial `json:"action_history"`
}

// --- Estado de la partida ---------------------------------------------------

// mesa guarda lo que hay que recordar de una partida para traducir cada mensaje.
type mesa struct {
	matchID string
	cfg     configJuego
	miSilla int
	ids     map[int]string // silla -> identificador del jugador
	tablero []botsdk.Carta
	ultimo  *botsdk.EstadoPublico // última foto de la mano en curso
	mano    int64                 // número de la mano en curso

	// Nivel de ciegas vigente. En las partidas largas y en los torneos de
	// Chipzen las ciegas suben: game_config solo trae las del principio, así
	// que el nivel se lee de lo que se puso en cada mano.
	cc, cg int64
}

// nuevaMesa arma la partida a partir de match_start.
func nuevaMesa(matchID string, s sobre) (*mesa, error) {
	if s.GameConfig == nil {
		return nil, fmt.Errorf("match_start sin game_config")
	}
	m := &mesa{matchID: matchID, cfg: *s.GameConfig, miSilla: -1, ids: map[int]string{},
		cc: s.GameConfig.SmallBlind, cg: s.GameConfig.BigBlind}
	if s.YourSeat != nil {
		m.miSilla = *s.YourSeat
	}
	for _, a := range s.Seats {
		if a.IsSelf {
			m.miSilla = a.Seat
		}
		// El nombre es estable entre partidas; el participant_id cambia cada
		// vez. Con el nombre, lo aprendido de un rival sirve si se repite.
		id := a.DisplayName
		if id == "" {
			id = a.ParticipantID
		}
		if a.IsSelf {
			id = "yo:" + id
		}
		m.ids[a.Seat] = id
	}
	if m.miSilla < 0 || m.ids[m.miSilla] == "" {
		return nil, fmt.Errorf("match_start sin mi asiento")
	}
	// Dos jugadores con el mismo nombre se confundirían en el perfil.
	vistos := map[string]int{}
	for _, silla := range m.sillas() {
		id := m.ids[silla]
		if vistos[id]++; vistos[id] > 1 {
			m.ids[silla] = fmt.Sprintf("%s#%d", id, silla)
		}
	}
	return m, nil
}

// sillas devuelve las sillas de la mesa en orden.
func (m *mesa) sillas() []int {
	var sillas []int
	for silla := range m.ids {
		sillas = append(sillas, silla)
	}
	slices.Sort(sillas)
	return sillas
}

// idMano distingue las manos de partidas distintas: el número de mano se repite.
func (m *mesa) idMano(n int64) string {
	corto := m.matchID
	if len(corto) > 8 {
		corto = corto[:8]
	}
	return fmt.Sprintf("%s-%d", corto, n)
}

// --- Cartas -----------------------------------------------------------------

func parseCarta(s string) (botsdk.Carta, bool) {
	if len(s) != 2 {
		return botsdk.Carta{}, false
	}
	var c botsdk.Carta
	switch s[0] {
	case 'T':
		c.Rango = botsdk.Diez
	case 'J':
		c.Rango = botsdk.Jota
	case 'Q':
		c.Rango = botsdk.Reina
	case 'K':
		c.Rango = botsdk.Rey
	case 'A':
		c.Rango = botsdk.As
	default:
		if s[0] < '2' || s[0] > '9' {
			return botsdk.Carta{}, false
		}
		c.Rango = botsdk.Rango(s[0] - '0')
	}
	switch s[1] {
	case 'c':
		c.Palo = botsdk.Treboles
	case 'd':
		c.Palo = botsdk.Diamantes
	case 'h':
		c.Palo = botsdk.Corazones
	case 's':
		c.Palo = botsdk.Picas
	default:
		return botsdk.Carta{}, false
	}
	return c, true
}

func parseCartas(ss []string) []botsdk.Carta {
	salida := make([]botsdk.Carta, 0, len(ss))
	for _, s := range ss {
		if c, ok := parseCarta(s); ok {
			salida = append(salida, c)
		}
	}
	return salida
}

// parseMano devuelve las dos cartas privadas, o ok=false si no vienen bien.
func parseMano(ss []string) (botsdk.Mano, bool) {
	cartas := parseCartas(ss)
	if len(cartas) != 2 {
		return botsdk.Mano{}, false
	}
	return botsdk.Mano{cartas[0], cartas[1]}, true
}

// --- Estado -----------------------------------------------------------------

// estadoInicio arma la foto de inicio de mano: con las ciegas ya puestas y sin
// jugadas. La estrategia vuelve a jugar la mano desde aquí.
func (m *mesa) estadoInicio(r estadoRonda) botsdk.EstadoPublico {
	m.mano = r.HandNumber
	m.tablero = nil

	sillas := m.sillas()
	antes, despues := r.Stacks, r.PostBlindStacks
	if len(despues) != len(antes) {
		// Servidores viejos no mandan los stacks tras las ciegas: se calculan.
		despues = slices.Clone(antes)
		if len(sillas) == 2 {
			ciega := func(silla int, monto int64) {
				if silla < len(despues) {
					despues[silla] -= min(monto, despues[silla])
				}
			}
			otra := sillas[0]
			if otra == r.DealerSeat {
				otra = sillas[1]
			}
			ciega(r.DealerSeat, m.cc) // En heads-up el botón pone la chica.
			ciega(otra, m.cg)
		}
	}
	m.actualizarCiegas(antes, despues, r.DealerSeat)

	var jugadores []botsdk.JugadorPublico
	var mayor int64
	for _, silla := range sillas {
		if silla >= len(antes) || silla >= len(despues) {
			continue
		}
		puesto := antes[silla] - despues[silla]
		mayor = max(mayor, puesto)
		jugadores = append(jugadores, botsdk.JugadorPublico{
			ID:            m.ids[silla],
			Nombre:        m.ids[silla],
			Saldo:         despues[silla],
			ApuestaRonda:  puesto,
			Activo:        true,
			EnTorneo:      true,
			AllIn:         despues[silla] == 0 && puesto > 0,
			EnMano:        true,
			PosicionSilla: silla,
		})
	}

	estado := botsdk.EstadoPublico{
		IDMano:        m.idMano(r.HandNumber),
		Etapa:         botsdk.PreFlop,
		Pozo:          r.Pot,
		ApuestaActual: mayor,
		SubidaMinima:  max(m.cg, 1),
		CiegaChica:    m.cc,
		CiegaGrande:   m.cg,
		PosicionBoton: r.DealerSeat,
		Jugadores:     jugadores,
	}
	m.ultimo = &estado
	return estado
}

// actualizarCiegas sube el nivel de ciegas según lo que se puso al empezar la
// mano. Una ciega puesta por alguien que quedó all-in al ponerla puede ser
// menor que el nivel real, así que esa no cuenta. Las ciegas nunca bajan.
func (m *mesa) actualizarCiegas(antes, despues []int64, dealer int) {
	sillas := m.sillas()
	if len(sillas) != 2 || dealer >= len(antes) || dealer >= len(despues) {
		return // Solo heads-up, que es lo único que Chipzen juega en remoto.
	}
	otra := sillas[0]
	if otra == dealer {
		otra = sillas[1]
	}
	if otra >= len(antes) || otra >= len(despues) {
		return
	}
	// En heads-up el botón pone la chica y el otro la grande.
	if chica := antes[dealer] - despues[dealer]; chica > 0 && despues[dealer] > 0 {
		m.cc = max(m.cc, chica)
	}
	if grande := antes[otra] - despues[otra]; grande > 0 && despues[otra] > 0 {
		m.cg = max(m.cg, grande)
	}
	// Si la grande quedó all-in, se deduce de la chica con la proporción inicial.
	if m.cfg.SmallBlind > 0 {
		m.cg = max(m.cg, m.cc*m.cfg.BigBlind/m.cfg.SmallBlind)
	}
}

// esBlindOAnte son las entradas sintéticas del historial: las ciegas ya están
// en la foto de inicio, así que no se pasan como jugadas.
func esBlindOAnte(accion string) bool {
	return accion == "post_small_blind" || accion == "post_big_blind" || accion == "post_ante"
}

// historial convierte el historial de Chipzen al del SDK de PokerFight. Los
// montos de las subidas son el total de la ronda, igual que allá; los de las
// igualadas no se pasan porque la estrategia los recalcula.
func (m *mesa) historial(entradas []entradaHistorial) []botsdk.AccionRegistrada {
	var salida []botsdk.AccionRegistrada
	for _, e := range entradas {
		var accion botsdk.Accion
		switch e.Action {
		case "fold":
			accion.Tipo = botsdk.Fold
		case "check":
			accion.Tipo = botsdk.Check
		case "call":
			accion.Tipo = botsdk.Call
		case "raise":
			accion = botsdk.Accion{Tipo: botsdk.Raise, Monto: e.Amount}
		default:
			continue
		}
		salida = append(salida, botsdk.AccionRegistrada{
			IDJugador: m.ids[e.Seat],
			Etapa:     botsdk.Etapa(e.Phase),
			Accion:    accion,
		})
	}
	return salida
}

// rondaActual calcula cuánto lleva apostado cada silla en la calle en curso, y
// quién sigue en la mano.
func rondaActual(entradas []entradaHistorial, fase string) (apostado map[int]int64, retirados map[int]bool) {
	apostado, retirados = map[int]int64{}, map[int]bool{}
	for _, e := range entradas {
		if e.Action == "fold" {
			retirados[e.Seat] = true
		}
		if e.Phase != fase {
			continue
		}
		switch e.Action {
		case "post_small_blind", "post_big_blind", "raise":
			apostado[e.Seat] = e.Amount
		case "call":
			apostado[e.Seat] += e.Amount
		}
	}
	return apostado, retirados
}

// turno arma el Turno que entiende la estrategia a partir de un turn_request.
func (m *mesa) turno(s sobre, t estadoTurno) (botsdk.Turno, error) {
	mano, okMano := parseMano(t.YourHoleCards)
	m.tablero = parseCartas(t.Board)
	m.mano = t.HandNumber

	apostado, retirados := rondaActual(t.ActionHistory, t.Phase)

	// Los rivales vienen ordenados por silla, sin contar la mía.
	var rivales []int
	for _, silla := range m.sillas() {
		if silla != m.miSilla {
			rivales = append(rivales, silla)
		}
	}
	if len(rivales) != len(t.OpponentStacks) {
		return botsdk.Turno{}, fmt.Errorf("opponent_stacks trae %d saldos y la mesa tiene %d rivales", len(t.OpponentStacks), len(rivales))
	}

	actual := apostado[m.miSilla] + t.ToCall // La apuesta más alta de la calle.
	for _, v := range apostado {
		actual = max(actual, v)
	}

	jugador := func(silla int, saldo int64) botsdk.JugadorPublico {
		return botsdk.JugadorPublico{
			ID:            m.ids[silla],
			Nombre:        m.ids[silla],
			Saldo:         saldo,
			ApuestaRonda:  apostado[silla],
			Activo:        !retirados[silla],
			EnTorneo:      true,
			AllIn:         saldo == 0 && !retirados[silla],
			EnMano:        true,
			PosicionSilla: silla,
		}
	}
	yo := jugador(m.miSilla, t.YourStack)
	jugadores := []botsdk.JugadorPublico{yo}
	for i, silla := range rivales {
		jugadores = append(jugadores, jugador(silla, t.OpponentStacks[i]))
	}
	slices.SortFunc(jugadores, func(a, b botsdk.JugadorPublico) int { return a.PosicionSilla - b.PosicionSilla })

	incremento := t.MinRaise - actual
	if incremento <= 0 {
		incremento = max(m.cg, 1)
	}
	dealer := 0
	if m.ultimo != nil {
		dealer = m.ultimo.PosicionBoton
	}
	estado := botsdk.EstadoPublico{
		IDMano:            m.idMano(t.HandNumber),
		Etapa:             botsdk.Etapa(t.Phase),
		Comunitarias:      m.tablero,
		Pozo:              t.Pot,
		ApuestaActual:     actual,
		SubidaMinima:      incremento,
		CiegaChica:        m.cc,
		CiegaGrande:       m.cg,
		PosicionBoton:     dealer,
		Jugadores:         jugadores,
		HistorialAcciones: m.historial(t.ActionHistory),
	}
	m.ultimo = &estado

	plazo := s.TimeoutMs
	if plazo <= 0 {
		plazo = s.TurnTimeoutMs
	}
	turno := botsdk.Turno{
		IDJugador: m.ids[m.miSilla],
		Silla:     m.miSilla,
		Yo:        yo,
		Estado:    estado,
		Validas:   validas(s.ValidActions, t),
		Timeout:   time.Duration(plazo) * time.Millisecond,
	}
	if okMano {
		turno.Mano = mano
	}
	return turno, nil
}

// validas traduce las acciones legales de Chipzen a las del SDK de PokerFight.
// Chipzen no tiene bet ni all-in: apostar es un raise, y el all-in es un raise
// por todo el stack (o un call, si pagar ya cuesta todo).
func validas(acciones []string, t estadoTurno) []botsdk.TipoAccion {
	var salida []botsdk.TipoAccion
	puedeSubir, puedePagar := false, false
	for _, a := range acciones {
		switch a {
		case "fold":
			salida = append(salida, botsdk.Fold)
		case "check":
			salida = append(salida, botsdk.Check)
		case "call":
			salida = append(salida, botsdk.Call)
			puedePagar = true
		case "raise":
			puedeSubir = true
			if t.ToCall > 0 {
				salida = append(salida, botsdk.Raise)
			} else {
				salida = append(salida, botsdk.Bet)
			}
		}
	}
	if puedeSubir || (puedePagar && t.ToCall >= t.YourStack) {
		salida = append(salida, botsdk.AllIn)
	}
	return salida
}

// --- Acción de vuelta -------------------------------------------------------

// respuesta es la acción en el formato de turn_action de Chipzen.
type respuesta struct {
	Accion string
	Monto  int64 // Solo en raise: el total de la calle.
}

func (r respuesta) params() map[string]any {
	if r.Accion == "raise" {
		return map[string]any{"amount": r.Monto}
	}
	return map[string]any{}
}

// segura es la jugada que haría la mesa por el bot: pasar si es gratis, retirarse
// si no. Si ninguna está permitida, la primera legal.
func segura(validas []string) respuesta {
	for _, preferida := range []string{"check", "fold", "call"} {
		if slices.Contains(validas, preferida) {
			return respuesta{Accion: preferida}
		}
	}
	if len(validas) > 0 {
		return respuesta{Accion: validas[0]}
	}
	return respuesta{Accion: "fold"}
}

// aChipzen traduce la acción elegida por la estrategia. Lo que no sea legal en
// este turno se cambia por la jugada segura.
func aChipzen(a botsdk.Accion, t estadoTurno, validas []string) respuesta {
	legal := func(accion string) bool { return slices.Contains(validas, accion) }
	subir := func(monto int64) respuesta {
		if !legal("raise") {
			return segura(validas)
		}
		minimo := min(t.MinRaise, t.MaxRaise)
		return respuesta{Accion: "raise", Monto: max(minimo, min(monto, t.MaxRaise))}
	}

	switch a.Tipo {
	case botsdk.Fold:
		if legal("fold") {
			return respuesta{Accion: "fold"}
		}
	case botsdk.Check:
		if legal("check") {
			return respuesta{Accion: "check"}
		}
	case botsdk.Call:
		if legal("call") {
			return respuesta{Accion: "call"}
		}
	case botsdk.Bet, botsdk.Raise:
		return subir(a.Monto)
	case botsdk.AllIn:
		if legal("raise") {
			return subir(t.MaxRaise)
		}
		if legal("call") {
			return respuesta{Accion: "call"}
		}
	}
	return segura(validas)
}

// --- Fin de mano ------------------------------------------------------------

// finDeMano arma lo que el cerebro necesita al terminar una mano: la foto final
// (con el historial completo y quién se retiró) y el resultado.
func (m *mesa) finDeMano(r resultadoRonda) (botsdk.EstadoPublico, botsdk.ResultadoMano) {
	var final botsdk.EstadoPublico
	if m.ultimo != nil {
		final = *m.ultimo
		final.Jugadores = slices.Clone(m.ultimo.Jugadores)
	} else {
		final.IDMano = m.idMano(r.HandNumber)
	}
	final.IDMano = m.idMano(r.HandNumber)
	final.HistorialAcciones = m.historial(r.ActionHistory)
	_, retirados := rondaActual(r.ActionHistory, "")
	for i := range final.Jugadores {
		if retirados[final.Jugadores[i].PosicionSilla] {
			final.Jugadores[i].Activo = false
		}
	}

	resultado := botsdk.ResultadoMano{
		IDMano:       m.idMano(r.HandNumber),
		Comunitarias: m.tablero,
		Mostradas:    map[string]botsdk.Mano{},
		Descripcion:  map[string]string{},
	}
	for _, p := range r.Payouts {
		resultado.Repartos = append(resultado.Repartos, botsdk.Reparto{IDJugador: m.ids[p.Seat], Monto: p.Amount})
	}
	for _, sd := range r.Showdown {
		if mano, ok := parseMano(sd.HoleCards); ok {
			resultado.Mostradas[m.ids[sd.Seat]] = mano
			resultado.Descripcion[m.ids[sd.Seat]] = sd.HandRank
		}
	}
	return final, resultado
}
