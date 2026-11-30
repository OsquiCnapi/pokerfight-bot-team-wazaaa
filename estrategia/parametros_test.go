package estrategia

import "testing"

// En los duelos de Chipzen la aversión al riesgo no debe cambiar a mitad de
// partida: el cerebro pasa a la reserva "final" solo, a las 55 manos o al
// empezar una mesa con stacks iguales, y en heads-up eso no significa nada.
func TestHeadsUpNoCambiaDeModoAMitadDePartida(t *testing.T) {
	p := HeadsUp()
	if p.ReservaCiegas != p.ReservaFinal {
		t.Errorf("reserva %v y reserva_final %v deben ser iguales", p.ReservaCiegas, p.ReservaFinal)
	}
	if p.Abrir <= PorDefecto().Abrir {
		t.Errorf("en heads-up se abre con más manos que en mesa llena: abrir %v", p.Abrir)
	}
}
