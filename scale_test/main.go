package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

func simulateAgent(id string, token string, wg *sync.WaitGroup, connCount *int64, failCount *int64) {
	defer wg.Done()
	u := url.URL{Scheme: "ws", Host: "localhost:9090", Path: "/ws"}

	conn, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		log.Printf("Agent %s failed to connect: %v", id, err)
		atomic.AddInt64(failCount, 1)
		return
	}
	defer conn.Close()
	atomic.AddInt64(connCount, 1)

	conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPingHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return conn.WriteMessage(websocket.PongMessage, nil)
	})

	// Heartbeat loop
	for i := 0; i < 5; i++ {
		hb := protocol.Heartbeat{
			NodeID: id,
			CPU:    10.0 + float64(i),
			RAM:    128.0,
			Disk:   1000,
			Token:  token,
		}
		env := protocol.NewEnvelope(protocol.TypeHeartbeat, hb)
		data := protocol.MarshalEnv(env)

		conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
			log.Printf("Agent %s write failed: %v", id, err)
			return
		}

		// Also try to read any incoming commands
		conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err == nil {
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) == nil && env.Type == protocol.TypeCommand {
				cmd, _ := protocol.UnmarshalCommand(env.Data)
				log.Printf("Agent %s got command: %s", id, cmd.Action)
				// Send result back
				result := protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: "ok"}
				resp := protocol.NewEnvelope(protocol.TypeResult, result)
				conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(resp))
			}
		}

		time.Sleep(10 * time.Second)
	}

	log.Printf("Agent %s done", id)
}

func main() {
	token := ""
	fmt.Println("=== Mega-Scale Test: 1,000 Agents ===")

	var wg sync.WaitGroup
	var connCount, failCount int64

	start := time.Now()
	for i := 1; i <= 1000; i++ {
		wg.Add(1)
		id := fmt.Sprintf("vps-node-%d", i)
		go simulateAgent(id, token, &wg, &connCount, &failCount)
	}

	wg.Wait()
	elapsed := time.Since(start)

	fmt.Printf("=== Results ===\n")
	fmt.Printf("  Connected:  %d\n", atomic.LoadInt64(&connCount))
	fmt.Printf("  Failed:     %d\n", atomic.LoadInt64(&failCount))
	fmt.Printf("  Total time: %v\n", elapsed)
	fmt.Printf("  Concurrency: ~%.0f agents/sec\n", float64(1000)/elapsed.Seconds())

	if atomic.LoadInt64(&failCount) == 0 {
		fmt.Println("  STATUS: ✅ All agents connected and sent heartbeats")
	} else {
		fmt.Println("  STATUS: ⚠️ Some agents failed to connect")
	}
}
