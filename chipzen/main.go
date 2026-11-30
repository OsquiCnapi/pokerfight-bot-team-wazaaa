// Adaptador de "El Tiburón Wazaaa" para Chipzen (https://chipzen.ai).
//
// Chipzen no publica un SDK en Go, pero permite conectar un bot de cualquier
// lenguaje con su API externa: un WebSocket de lobby que avisa cuándo hay
// partida y un WebSocket por partida. Este programa habla ese protocolo y le
// pasa cada decisión a la misma estrategia que jugó PokerFight (paquete
// estrategia); no tiene lógica de poker propia.
//
// Uso:
//
//	go build -o bin/chipzen.exe ./chipzen
//	$env:CHIPZEN_TOKEN = "cz_extbot_..."
//	.\bin\chipzen.exe -bot-id <uuid-del-bot>
//
// El token se lee de CHIPZEN_TOKEN (o de -token) y nunca se escribe en el log.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/OsquiCnapi/pokerfight-bot-team-wazaaa/estrategia"
)

var (
	baseURL  = flag.String("base", "wss://chipzen.ai", "origen del servidor (wss://host). ws:// solo vale en localhost")
	botID    = flag.String("bot-id", "", "UUID del bot creado para uso por API")
	tokenArg = flag.String("token", "", "token cz_extbot_... (mejor usar la variable CHIPZEN_TOKEN: los argumentos quedan en el historial)")
	maximo   = flag.Int("max-matches", 0, "salir tras jugar esta cantidad de partidas (0 = sin límite)")
	detalle  = flag.Bool("detalle", false, "escribe en stderr cada decisión con su motivo")
	registro = flag.String("log", "", "además de la pantalla, escribe el registro en este archivo (agrega al final)")
	ajustes  = flag.String("ajustes", "", `cambia parámetros de la estrategia, en JSON. Ejemplo: {"reserva":20}`)
)

func main() {
	flag.Parse()
	var salida io.Writer = os.Stderr
	if *registro != "" {
		archivo, err := os.OpenFile(*registro, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			log.Fatalf("no se pudo abrir -log: %v", err)
		}
		defer archivo.Close()
		salida = io.MultiWriter(os.Stderr, archivo)
	}
	aviso := log.New(salida, "tiburon: ", log.LstdFlags)

	token := *tokenArg
	if token == "" {
		token = os.Getenv("CHIPZEN_TOKEN")
	}
	if !strings.HasPrefix(token, "cz_extbot_") {
		aviso.Fatal("falta el token: define CHIPZEN_TOKEN (empieza con cz_extbot_) o usa -token")
	}
	if *botID == "" {
		aviso.Fatal("falta -bot-id: es el UUID que muestra el panel de Chipzen al crear el bot")
	}
	base := strings.TrimRight(*baseURL, "/")
	if !strings.HasPrefix(base, "wss://") && !strings.HasPrefix(base, "ws://localhost") && !strings.HasPrefix(base, "ws://127.0.0.1") {
		aviso.Fatal("-base debe empezar con wss:// (ws:// solo se permite en localhost)")
	}

	cerebro := estrategia.Nuevo(uint64(time.Now().UnixNano()))
	// Chipzen juega duelos a eliminación: parámetros de heads-up. -ajustes
	// cambia valores sobre estos.
	cerebro.P = estrategia.HeadsUp()
	if *detalle {
		cerebro.Registro = log.New(salida, "", 0)
	}
	if *ajustes != "" {
		if err := json.Unmarshal([]byte(*ajustes), &cerebro.P); err != nil {
			aviso.Fatalf("-ajustes no es JSON válido: %v", err)
		}
	}
	b := &bot{cerebro: cerebro, aviso: aviso, token: token, base: base}

	ctx, cancelar := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancelar()

	if err := b.correr(ctx, cancelar, *botID, *maximo); err != nil {
		aviso.Fatal(err)
	}
	aviso.Print("adiós")
}

// correr mantiene la conexión al lobby y juega cada partida que llega. Si el
// lobby se cae lo vuelve a abrir: al reconectar, Chipzen reenvía las partidas
// en curso, así que reiniciar es seguro.
func (b *bot) correr(ctx context.Context, cancelar context.CancelFunc, id string, maxPartidas int) error {
	var (
		enCurso  sync.Map // match_id -> struct{}: evita jugar dos veces la misma
		lanzadas atomic.Int64
		todas    sync.WaitGroup
	)
	defer todas.Wait()

	espera := time.Second
	for {
		inicio := time.Now()
		err := b.lobby(ctx, id, func(av avisoMatched) {
			if _, ya := enCurso.LoadOrStore(av.MatchID, struct{}{}); ya {
				return
			}
			if maxPartidas > 0 && lanzadas.Add(1) > int64(maxPartidas) {
				return
			}
			b.aviso.Printf("partida %s: me toca (rankeada: %t, retomada: %t)", av.MatchID, av.Rated, av.Resume)
			todas.Add(1)
			go func() {
				defer todas.Done()
				defer enCurso.Delete(av.MatchID)
				if err := b.jugar(ctx, av); err != nil && ctx.Err() == nil {
					b.aviso.Printf("partida %s: %v", av.MatchID, err)
				}
				if maxPartidas > 0 && lanzadas.Load() >= int64(maxPartidas) {
					cancelar()
				}
			}()
		})
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errFatal) {
			return err
		}
		if time.Since(inicio) > time.Minute {
			espera = time.Second // La conexión funcionó un buen rato: el corte es nuevo.
		}
		b.aviso.Printf("lobby desconectado (%v); reintento en %s", err, espera)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(espera):
		}
		espera = min(espera*2, 30*time.Second)
	}
}

// lobby abre el lobby y atiende sus mensajes hasta que se cierre.
func (b *bot) lobby(ctx context.Context, id string, alLlegarPartida func(avisoMatched)) error {
	conn, resp, err := websocket.Dial(ctx, b.base+"/ws/external/bot/"+id, &websocket.DialOptions{
		HTTPHeader: http.Header{"User-Agent": {nombreCliente + "/" + versionCliente}},
	})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound) {
			return fmt.Errorf("%w: el servidor rechazó la conexión al lobby (HTTP %d): revisa el bot-id y el token", errFatal, resp.StatusCode)
		}
		return err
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
	if err := enviar(map[string]string{"type": "authenticate", "token": b.token}); err != nil {
		return err
	}

	for {
		_, datos, err := conn.Read(ctx)
		if err != nil {
			reason := ""
			var cierre websocket.CloseError
			if errors.As(err, &cierre) {
				reason = cierre.Reason
			}
			switch websocket.CloseStatus(err) {
			case 4001:
				return fmt.Errorf("%w: token o bot-id inválidos (cierre 4001)", errFatal)
			case 4002:
				return fmt.Errorf("%w: el token fue revocado (cierre 4002)", errFatal)
			case 4000:
				if strings.Contains(strings.ToLower(reason), "replaced") {
					return fmt.Errorf("%w: otra copia del bot se conectó con el mismo token y esta quedó fuera", errFatal)
				}
			}
			return err
		}

		var msg struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(datos, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "hello":
			b.aviso.Print("conectado al lobby de Chipzen: esperando partida")
			enviar(map[string]any{"type": "hello", "client_name": nombreCliente, "client_version": versionCliente, "capabilities": []string{}})
		case "ping":
			enviar(map[string]string{"type": "pong"})
		case "matched":
			var av avisoMatched
			if json.Unmarshal(datos, &av) == nil && av.MatchID != "" && av.GatewayWSURL != "" {
				alLlegarPartida(av)
			}
		}
	}
}
