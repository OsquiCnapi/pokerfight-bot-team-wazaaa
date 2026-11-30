package estrategia

// Parametros junta los números de la estrategia que se eligieron midiendo:
// cada uno se probó jugando miles de mesas contra los bots del kit
// (herramientas/medir) y se quedó el valor que más fichas dejó sin subir la
// frecuencia de quiebra.
//
// Están en un solo lugar para poder cambiarlos sin recompilar durante las
// pruebas (flag -ajustes de main.go, en JSON).
type Parametros struct {
	// ReservaCiegas regula la aversión al riesgo (ver situacion.valor). Con
	// menos reserva el bot evita más las apuestas que pueden eliminarlo.
	ReservaCiegas float64 `json:"reserva"`
	// ReservaFinal es la reserva en la mesa final. Ahí solo cuenta ganar, así
	// que conviene arriesgar más que en la clasificatoria, donde lo primero es
	// no quedar eliminado.
	ReservaFinal float64 `json:"reserva_final"`

	// MezclaRetiro decide cómo se estima con qué manos un rival tira o paga
	// una apuesta nuestra: 1 = "tira lo peor de lo que tiene" (relativo a su
	// rango), 0 = "tira las manos por debajo de cierta fuerza" (absoluto).
	MezclaRetiro float64 `json:"mezcla_retiro"`
	// MezclaPago es lo mismo al leer el rango de un rival que pagó.
	MezclaPago float64 `json:"mezcla_pago"`

	// SubirSiPagan es la equidad mínima contra el rango que paga para subir
	// por valor; SubirSiSeRetiran, la probabilidad mínima de que se retiren
	// para subir de farol.
	SubirSiPagan     float64 `json:"subir_si_pagan"`
	SubirSiSeRetiran float64 `json:"subir_si_se_retiran"`

	// ExigeFarol es cuánto mejor que pasar (en fracción del pozo) tiene que
	// salir un farol puro para hacerlo; ExigeApuesta, lo mismo para el resto
	// de las apuestas.
	ExigeFarol   float64 `json:"exige_farol"`
	ExigeApuesta float64 `json:"exige_apuesta"`

	// MargenPagar es la equidad extra, sobre el precio, que se pide para
	// pagar antes del river; MargenPagarRiver, en el river.
	MargenPagar      float64 `json:"margen_pagar"`
	MargenPagarRiver float64 `json:"margen_pagar_river"`

	// Abrir escala los rangos con que se abre preflop (1 = los de la tabla).
	Abrir float64 `json:"abrir"`

	// PriorsHU hace que, en las manos de dos jugadores, el modelo de rivales
	// parta de lo que hace un bot típico en heads-up (juega y sube mucho más)
	// en vez de lo que hace en una mesa de cinco.
	PriorsHU bool `json:"priors_hu"`
}

// HeadsUp devuelve los parámetros para duelos de dos jugadores a eliminación,
// como las partidas de Chipzen. Ahí solo cuenta ganar el duelo, así que:
//
//   - Se abre con el 77% de las manos desde la ciega chica (Abrir 1.6 sobre el
//     48% de la tabla). En heads-up retirarse desde la ciega chica regala mucho.
//   - La aversión a quebrar es baja y no cambia a mitad de partida (las dos
//     reservas en 200 ciegas): jugarse el stack entero pide ~58% de equidad en
//     vez de ~75%.
//
// Medido el 29/11/2026 (herramientas/medir, 2 jugadores, 10 000 fichas, 50/100,
// tope 300 manos): en duelo directo contra PorDefecto gana ~69% de las partidas
// (el control PorDefecto contra sí mismo da 49% ± 1.3%); contra los bots del
// kit queda igual que PorDefecto (89% contra 88% de partidas ganadas).
func HeadsUp() Parametros {
	p := PorDefecto()
	p.Abrir = 1.6
	p.ReservaCiegas = 200
	p.ReservaFinal = 200
	return p
}

// PorDefecto devuelve los parámetros con los que juega el bot.
func PorDefecto() Parametros {
	return Parametros{
		ReservaCiegas:    20,
		ReservaFinal:     60,
		MezclaRetiro:     0,
		MezclaPago:       0,
		SubirSiPagan:     0.72,
		SubirSiSeRetiran: 0.55,
		ExigeFarol:       0.06,
		ExigeApuesta:     0.02,
		MargenPagar:      0.035,
		MargenPagarRiver: 0.015,
		Abrir:            1,
	}
}
