package rivales

import (
	"math"
	"testing"
)

func cerca(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// Sin manos vistas, un perfil estima con los priors: los de mesa llena por
// defecto y los de heads-up cuando el modelo lo indica.
func TestPriorsSegunTamanoDeMesa(t *testing.T) {
	m := NuevoModelo()

	llena := m.De("rival")
	if !cerca(llena.FrecAbrir(), 0.15) || !cerca(llena.Entra(), 0.35) {
		t.Errorf("mesa llena: abre %.3f entra %.3f, quería 0.15 y 0.35", llena.FrecAbrir(), llena.Entra())
	}
	if !cerca(llena.ProbRetiroPre(1, 3, false), 0.48+0.035*3) {
		t.Errorf("mesa llena: retiro ante 3 ciegas %.3f", llena.ProbRetiroPre(1, 3, false))
	}

	m.HeadsUp = true
	hu := m.De("rival")
	if !cerca(hu.FrecAbrir(), 0.55) || !cerca(hu.Entra(), 0.65) || !cerca(hu.FrecApuesta(), 0.45) {
		t.Errorf("heads-up: abre %.3f entra %.3f apuesta %.3f", hu.FrecAbrir(), hu.Entra(), hu.FrecApuesta())
	}
	if !cerca(hu.ProbRetiroPre(1, 3, false), 0.30+0.035*3) {
		t.Errorf("heads-up: retiro ante 3 ciegas %.3f, quería 0.405", hu.ProbRetiroPre(1, 3, false))
	}

	// Es el mismo perfil: lo aprendido se conserva al cambiar de tamaño de mesa.
	m.HeadsUp = false
	if m.De("rival") != hu || !cerca(m.De("rival").FrecAbrir(), 0.15) {
		t.Error("al volver a mesa llena el perfil debía ser el mismo y estimar con los priors de mesa llena")
	}
}

// Con muchos datos mandan los datos, no el prior.
func TestLosDatosMandanSobreElPrior(t *testing.T) {
	m := NuevoModelo()
	m.HeadsUp = true
	p := m.De("rival")
	p.SinSubida, p.Abrio = 200, 20 // Abre solo el 10 %.
	if got := p.FrecAbrir(); got > 0.13 {
		t.Errorf("con 200 decisiones la frecuencia debía acercarse al 10%%, dio %.3f", got)
	}
}
