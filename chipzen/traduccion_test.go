package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/aicspucp/pokerfight-arena-participantes/pkg/botsdk"

	"github.com/OsquiCnapi/pokerfight-bot-team-wazaaa/partida"
)

// Los mensajes de estas pruebas son los del ejemplo de mano completa de
// docs/protocol/POKER-GAME-STATE-PROTOCOL.md de chipzen-sdk (ciegas 5/10, stacks
// de 1000, el asiento 0 es el botón y sube a 30).

const matchStartDelEjemplo = `{
  "type": "match_start", "match_id": "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
  "seats": [
    {"seat": 0, "display_name": "Bot A", "participant_id": "p_abc123", "is_self": false},
    {"seat": 1, "display_name": "Bot B", "participant_id": "p_def456", "is_self": true}
  ],
  "game_config": {"variant": "nlhe", "starting_stack": 1000, "small_blind": 5, "big_blind": 10, "ante": 0, "num_players": 2},
  "turn_timeout_ms": 5000, "your_seat": 1
}`

const rondaDelEjemplo = `{"hand_number": 1, "dealer_seat": 0, "your_hole_cards": ["Jd", "Tc"], "pot": 15,
  "post_blind_stacks": [995, 990], "stacks": [1000, 1000]}`

const turnoDelEjemplo = `{
  "type": "turn_request", "match_id": "a1b2c3d4-e5f6-7890-abcd-ef1234567890", "seat": 1,
  "request_id": "req_2b3c4d5e6f7a", "timeout_ms": 5000, "valid_actions": ["fold", "call", "raise"],
  "state": {
    "hand_number": 1, "phase": "preflop", "board": [], "your_hole_cards": ["Jd", "Tc"],
    "pot": 40, "your_stack": 990, "opponent_stacks": [970], "to_call": 20, "min_raise": 50, "max_raise": 1000,
    "action_history": [
      {"seat": 0, "action": "post_small_blind", "amount": 5, "phase": "preflop", "is_timeout": false},
      {"seat": 1, "action": "post_big_blind", "amount": 10, "phase": "preflop", "is_timeout": false},
      {"seat": 0, "action": "raise", "amount": 30, "phase": "preflop", "is_timeout": false}
    ]
  }
}`

func mesaDePrueba(t *testing.T) *mesa {
	t.Helper()
	var s sobre
	if err := json.Unmarshal([]byte(matchStartDelEjemplo), &s); err != nil {
		t.Fatal(err)
	}
	m, err := nuevaMesa(s.MatchID, s)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCartas(t *testing.T) {
	for _, c := range []string{"As", "Td", "2c", "Kh", "9s"} {
		carta, ok := parseCarta(c)
		if !ok || carta.String() != c {
			t.Errorf("parseCarta(%q) = %v, %v", c, carta, ok)
		}
	}
	for _, c := range []string{"", "A", "1s", "Ax", "Asd", "10h"} {
		if _, ok := parseCarta(c); ok {
			t.Errorf("parseCarta(%q) debía fallar", c)
		}
	}
}

// El turno del ejemplo, traducido, tiene que dar lo que dice el protocolo.
func TestTurnoDelEjemplo(t *testing.T) {
	m := mesaDePrueba(t)
	if m.miSilla != 1 {
		t.Fatalf("mi silla = %d, quería 1", m.miSilla)
	}

	var r estadoRonda
	if err := json.Unmarshal([]byte(rondaDelEjemplo), &r); err != nil {
		t.Fatal(err)
	}
	inicio := m.estadoInicio(r)
	if inicio.Pozo != 15 || inicio.ApuestaActual != 10 || len(inicio.Jugadores) != 2 {
		t.Fatalf("foto de inicio mal armada: %+v", inicio)
	}

	var s sobre
	if err := json.Unmarshal([]byte(turnoDelEjemplo), &s); err != nil {
		t.Fatal(err)
	}
	var ts estadoTurno
	if err := json.Unmarshal(s.State, &ts); err != nil {
		t.Fatal(err)
	}
	turno, err := m.turno(s, ts)
	if err != nil {
		t.Fatal(err)
	}

	if turno.PorIgualar() != 20 {
		t.Errorf("por igualar = %d, quería 20", turno.PorIgualar())
	}
	if turno.SubidaMinima() != 50 {
		t.Errorf("subida mínima = %d, quería 50 (min_raise)", turno.SubidaMinima())
	}
	if turno.Techo() != 1000 {
		t.Errorf("techo = %d, quería 1000 (max_raise)", turno.Techo())
	}
	if turno.Estado.Pozo != 40 || turno.Yo.Saldo != 990 || turno.Yo.ApuestaRonda != 10 {
		t.Errorf("estado mal traducido: pozo %d, saldo %d, ronda %d", turno.Estado.Pozo, turno.Yo.Saldo, turno.Yo.ApuestaRonda)
	}
	for _, esperada := range []botsdk.TipoAccion{botsdk.Fold, botsdk.Call, botsdk.Raise, botsdk.AllIn} {
		if !turno.Puede(esperada) {
			t.Errorf("debería poder %s", esperada)
		}
	}
	if turno.Puede(botsdk.Check) || turno.Puede(botsdk.Bet) {
		t.Error("no debería poder pasar ni abrir apuesta")
	}

	// La estrategia vuelve a jugar la mano desde la foto de inicio: tiene que
	// llegar a la misma situación que cuenta el servidor.
	mano := partida.Reconstruir(&inicio, &turno.Estado)
	if !mano.Completa {
		t.Fatal("la mano no se pudo reconstruir desde la foto de inicio")
	}
	if mano.Pozo != 40 || mano.Apuesta != 30 {
		t.Errorf("reconstruida: pozo %d apuesta %d, quería 40 y 30", mano.Pozo, mano.Apuesta)
	}
	if len(mano.Jugadas) != 1 || mano.Jugadas[0].Total != 30 || mano.Jugadas[0].Jugador != m.ids[0] {
		t.Errorf("jugadas mal reconstruidas: %+v", mano.Jugadas)
	}
}

func TestIDsDistintosSiSeRepiteElNombre(t *testing.T) {
	s := sobre{
		GameConfig: &configJuego{BigBlind: 10, NumPlayers: 2},
		Seats: []asiento{
			{Seat: 0, DisplayName: "igual", IsSelf: false},
			{Seat: 1, DisplayName: "igual", IsSelf: true},
		},
	}
	m, err := nuevaMesa("m", s)
	if err != nil {
		t.Fatal(err)
	}
	if m.ids[0] == m.ids[1] {
		t.Errorf("los dos jugadores comparten ID: %q", m.ids[0])
	}
}

func TestAChipzen(t *testing.T) {
	ts := estadoTurno{ToCall: 20, MinRaise: 50, MaxRaise: 1000, YourStack: 990}
	validas := []string{"fold", "call", "raise"}

	casos := []struct {
		nombre string
		accion botsdk.Accion
		valid  []string
		quiero respuesta
	}{
		{"all-in es raise por todo el stack", botsdk.Accion{Tipo: botsdk.AllIn}, validas, respuesta{"raise", 1000}},
		{"subida normal", botsdk.Accion{Tipo: botsdk.Raise, Monto: 120}, validas, respuesta{"raise", 120}},
		{"subida corta se sube al mínimo", botsdk.Accion{Tipo: botsdk.Raise, Monto: 30}, validas, respuesta{"raise", 50}},
		{"subida enorme se recorta al máximo", botsdk.Accion{Tipo: botsdk.Raise, Monto: 99999}, validas, respuesta{"raise", 1000}},
		{"call", botsdk.Accion{Tipo: botsdk.Call}, validas, respuesta{Accion: "call"}},
		{"check ilegal se cambia por fold", botsdk.Accion{Tipo: botsdk.Check}, validas, respuesta{Accion: "fold"}},
		{"raise sin poder subir se cambia por la segura", botsdk.Accion{Tipo: botsdk.Raise, Monto: 100}, []string{"fold", "call"}, respuesta{Accion: "fold"}},
		{"all-in sin poder subir paga", botsdk.Accion{Tipo: botsdk.AllIn}, []string{"fold", "call"}, respuesta{Accion: "call"}},
	}
	for _, c := range casos {
		if got := aChipzen(c.accion, ts, c.valid); got != c.quiero {
			t.Errorf("%s: %+v, quería %+v", c.nombre, got, c.quiero)
		}
	}

	// Con el mínimo por encima del stack, la única subida legal es el all-in.
	corto := estadoTurno{ToCall: 20, MinRaise: 500, MaxRaise: 120, YourStack: 110}
	if got := aChipzen(botsdk.Accion{Tipo: botsdk.AllIn}, corto, validas); got != (respuesta{"raise", 120}) {
		t.Errorf("all-in corto: %+v", got)
	}
}

func TestSegura(t *testing.T) {
	if got := segura([]string{"fold", "check", "raise"}); got.Accion != "check" {
		t.Errorf("con check libre debía pasar, jugó %s", got.Accion)
	}
	if got := segura([]string{"fold", "call", "raise"}); got.Accion != "fold" {
		t.Errorf("sin check debía retirarse, jugó %s", got.Accion)
	}
	if got := segura(nil); got.Accion != "fold" {
		t.Errorf("sin acciones debía retirarse, jugó %s", got.Accion)
	}
}

func TestRondaActual(t *testing.T) {
	historia := []entradaHistorial{
		{Seat: 0, Action: "post_small_blind", Amount: 5, Phase: "preflop"},
		{Seat: 1, Action: "post_big_blind", Amount: 10, Phase: "preflop"},
		{Seat: 0, Action: "raise", Amount: 30, Phase: "preflop"},
		{Seat: 1, Action: "call", Amount: 20, Phase: "preflop"},
		{Seat: 1, Action: "raise", Amount: 20, Phase: "flop"},
	}
	flop, _ := rondaActual(historia, "flop")
	if flop[1] != 20 || flop[0] != 0 {
		t.Errorf("flop: %v", flop)
	}
	pre, _ := rondaActual(historia, "preflop")
	if pre[0] != 30 || pre[1] != 30 {
		t.Errorf("preflop: %v", pre)
	}
	_, retirados := rondaActual(append(historia, entradaHistorial{Seat: 0, Action: "fold", Phase: "flop"}), "")
	if !retirados[0] || retirados[1] {
		t.Errorf("retirados: %v", retirados)
	}
}

func TestValidasTraduceBetYRaise(t *testing.T) {
	gratis := validas([]string{"check", "raise", "fold"}, estadoTurno{ToCall: 0, YourStack: 500})
	if !slices.Contains(gratis, botsdk.Bet) || slices.Contains(gratis, botsdk.Raise) {
		t.Errorf("sin apuesta pendiente debía poder Bet y no Raise: %v", gratis)
	}
	pagarTodo := validas([]string{"fold", "call"}, estadoTurno{ToCall: 500, YourStack: 300})
	if !slices.Contains(pagarTodo, botsdk.AllIn) {
		t.Errorf("pagar que cuesta todo el stack debía contar como all-in: %v", pagarTodo)
	}
}

// Las ciegas suben durante la partida: el nivel sale de lo que se puso en cada
// mano, no de game_config.
func TestCiegasQueSuben(t *testing.T) {
	m := mesaDePrueba(t) // Empieza con 5/10.

	// Mano con ciegas 10/20 (el botón, silla 0, pone la chica).
	subida := m.estadoInicio(estadoRonda{HandNumber: 30, DealerSeat: 0, Pot: 30,
		Stacks: []int64{1000, 1000}, PostBlindStacks: []int64{990, 980}})
	if subida.CiegaGrande != 20 || subida.CiegaChica != 10 {
		t.Fatalf("ciegas %d/%d, quería 10/20", subida.CiegaChica, subida.CiegaGrande)
	}

	// La grande queda all-in con 15 fichas: no por eso bajan las ciegas.
	corta := m.estadoInicio(estadoRonda{HandNumber: 31, DealerSeat: 1, Pot: 25,
		Stacks: []int64{15, 1985}, PostBlindStacks: []int64{0, 1975}})
	if corta.CiegaGrande != 20 {
		t.Errorf("con la grande all-in el nivel bajó a %d", corta.CiegaGrande)
	}

	// Ahora la chica pone 25 y la grande queda all-in: la grande se deduce (50).
	deducida := m.estadoInicio(estadoRonda{HandNumber: 32, DealerSeat: 1, Pot: 55,
		Stacks: []int64{30, 1970}, PostBlindStacks: []int64{0, 1945}})
	if deducida.CiegaGrande != 50 {
		t.Errorf("grande deducida = %d, quería 50", deducida.CiegaGrande)
	}

	// El turno siguiente usa el mismo nivel.
	ts := estadoTurno{HandNumber: 32, Phase: "preflop", YourHoleCards: []string{"As", "Kd"},
		Pot: 55, YourStack: 1945, OpponentStacks: []int64{0}, ToCall: 0, MinRaise: 100, MaxRaise: 1970}
	turno, err := m.turno(sobre{ValidActions: []string{"check", "raise"}}, ts)
	if err != nil {
		t.Fatal(err)
	}
	if turno.Estado.CiegaGrande != 50 {
		t.Errorf("el turno usa ciega grande %d, quería 50", turno.Estado.CiegaGrande)
	}
}
