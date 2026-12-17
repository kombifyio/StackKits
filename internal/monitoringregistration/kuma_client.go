package monitoringregistration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Uptime Kuma speaks Socket.IO v4 over Engine.IO v4. This is the smallest
// client that can list, add and delete monitors: one websocket, packets read in
// order, pings answered, everything else ignored.

const (
	kumaSessionBudget = 45 * time.Second
	kumaFrameLimit    = 8 << 20
)

type kumaMonitor struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Interval    int    `json:"interval"`
	IgnoreTLS   bool   `json:"ignoreTls"`
}

type kumaSession struct {
	conn          *websocket.Conn
	cancel        context.CancelFunc
	ctx           context.Context
	nextAck       int
	authenticated bool
	monitors      []kumaMonitor
}

func dialKuma(parent context.Context, address string) (*kumaSession, error) {
	ctx, cancel := context.WithTimeout(parent, kumaSessionBudget)
	conn, _, err := websocket.Dial(ctx, "ws://"+address+"/socket.io/?EIO=4&transport=websocket", nil)
	if err != nil {
		cancel()
		return nil, err
	}
	conn.SetReadLimit(kumaFrameLimit)
	s := &kumaSession{conn: conn, cancel: cancel, ctx: ctx}
	if _, err := s.next(func(p string) bool { return strings.HasPrefix(p, "0") }); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.write("40"); err != nil {
		s.Close()
		return nil, err
	}
	// Kuma answers the namespace connect, then either logs the socket in
	// itself (its own login is disabled: monitorList, then autoLogin) or asks
	// for a login StackKits does not hold.
	var listed bool
	for {
		packet, err := s.next(func(p string) bool { return strings.HasPrefix(p, "42") })
		if err != nil {
			s.Close()
			return nil, err
		}
		name, args, ok := decodeEvent(strings.TrimPrefix(packet, "42"))
		if !ok {
			continue
		}
		switch name {
		case "loginRequired":
			return s, nil
		case "monitorList":
			if len(args) > 0 {
				var list map[string]kumaMonitor
				if json.Unmarshal(args[0], &list) == nil {
					s.monitors = s.monitors[:0]
					for _, m := range list {
						s.monitors = append(s.monitors, m)
					}
					listed = true
				}
			}
		case "autoLogin":
			s.authenticated = true
		}
		if s.authenticated && listed {
			return s, nil
		}
	}
}

func (s *kumaSession) Close() {
	if s.conn != nil {
		_ = s.conn.Close(websocket.StatusNormalClosure, "")
	}
	s.cancel()
}

func (s *kumaSession) write(packet string) error {
	return s.conn.Write(s.ctx, websocket.MessageText, []byte(packet))
}

// next reads Engine.IO frames until one matches; it answers pings. A Socket.IO
// packet is the frame "4" followed by its type ("40" connect, "42" event, "43"
// acknowledgement, "44" error).
func (s *kumaSession) next(match func(string) bool) (string, error) {
	for {
		kind, raw, err := s.conn.Read(s.ctx)
		if err != nil {
			return "", err
		}
		if kind != websocket.MessageText || len(raw) == 0 {
			continue
		}
		frame := string(raw)
		switch frame[0] {
		case '0':
			if match(frame) {
				return frame, nil
			}
		case '1':
			return "", errors.New("uptime kuma closed the session")
		case '2':
			if err := s.conn.Write(s.ctx, websocket.MessageText, []byte("3")); err != nil {
				return "", err
			}
		case '4':
			if strings.HasPrefix(frame, "44") {
				return "", errors.New("uptime kuma refused the connection")
			}
			if match(frame) {
				return frame, nil
			}
		}
	}
}

// emit sends one event and waits for its acknowledgement.
func (s *kumaSession) emit(event string, args ...any) (json.RawMessage, error) {
	s.nextAck++
	id := strconv.Itoa(s.nextAck)
	payload, err := json.Marshal(append([]any{event}, args...))
	if err != nil {
		return nil, err
	}
	if err := s.write("42" + id + string(payload)); err != nil {
		return nil, err
	}
	packet, err := s.next(func(p string) bool {
		rest, ok := strings.CutPrefix(p, "43"+id)
		return ok && strings.HasPrefix(rest, "[")
	})
	if err != nil {
		return nil, err
	}
	var acks []json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimPrefix(packet, "43"+id)), &acks); err != nil || len(acks) == 0 {
		return nil, errors.New("uptime kuma answered without a result")
	}
	return acks[0], nil
}

type kumaAnswer struct {
	OK        bool   `json:"ok"`
	Msg       string `json:"msg"`
	MonitorID int    `json:"monitorID"`
}

func (s *kumaSession) call(event string, args ...any) (kumaAnswer, error) {
	raw, err := s.emit(event, args...)
	if err != nil {
		return kumaAnswer{}, err
	}
	var answer kumaAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		return answer, err
	}
	if !answer.OK {
		return answer, fmt.Errorf("uptime kuma refused %s: %s", event, answer.Msg)
	}
	return answer, nil
}

func (s *kumaSession) deleteMonitor(_ context.Context, id int) error {
	_, err := s.call("deleteMonitor", id)
	return err
}

func (s *kumaSession) addMonitor(_ context.Context, m Monitor) error {
	_, err := s.call("add", kumaMonitorPayload(m))
	return err
}

// kumaMonitorPayload is a complete HTTP monitor as Kuma's own editor submits
// it: Kuma stores what it receives, so every field carries its editor default.
func kumaMonitorPayload(m Monitor) map[string]any {
	return map[string]any{
		"type": "http", "name": m.Application, "description": ManagedMarkerPrefix + m.Application,
		"url": m.URL, "method": "GET", "interval": MonitorIntervalSeconds, "retryInterval": MonitorIntervalSeconds,
		"resendInterval": 0, "maxretries": 1, "timeout": 48, "notificationIDList": map[string]any{},
		"ignoreTls": m.IgnoreTLS, "upsideDown": false, "packetSize": 56, "expiryNotification": false,
		"maxredirects": 10, "accepted_statuscodes": []string{"200-299", "300-399", "401"},
		"dns_resolve_type": "A", "dns_resolve_server": "1.1.1.1", "docker_container": "", "docker_host": nil,
		"proxyId": nil, "parent": nil, "headers": nil, "body": nil, "authMethod": nil, "httpBodyEncoding": "json",
		"mqttUsername": "", "mqttPassword": "", "mqttTopic": "", "mqttSuccessMessage": "",
		"kafkaProducerBrokers": []string{}, "kafkaProducerSaslOptions": map[string]any{"mechanism": "None"},
		"kafkaProducerSsl": false, "kafkaProducerAllowAutoTopicCreation": false, "gamedigGivenPortOnly": true,
		"rabbitmqNodes": []string{}, "rabbitmqUsername": "", "rabbitmqPassword": "", "conditions": []any{},
	}
}

func decodeEvent(packet string) (string, []json.RawMessage, bool) {
	// An event without an ack id: ["name", args...].
	if !strings.HasPrefix(packet, "[") {
		return "", nil, false
	}
	var parts []json.RawMessage
	if json.Unmarshal([]byte(packet), &parts) != nil || len(parts) == 0 {
		return "", nil, false
	}
	var name string
	if json.Unmarshal(parts[0], &name) != nil {
		return "", nil, false
	}
	return name, parts[1:], true
}
