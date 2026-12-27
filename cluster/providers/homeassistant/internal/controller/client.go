package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type object = map[string]any

// Each reconcile gets a short-lived login. Never expose HA response bodies
// in errors: they can contain credentials, location and other private data.
type session struct {
	base, clientID  string
	access, refresh string
}

var transport = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *session) request(ctx context.Context, path string, input, out any) (int, error) {
	method, mime := http.MethodGet, "application/json"
	var body io.Reader
	if input != nil {
		method = http.MethodPost
		if form, ok := input.(url.Values); ok {
			mime = "application/x-www-form-urlencoded"
			body = strings.NewReader(form.Encode())
		} else {
			data, err := json.Marshal(input)
			if err != nil {
				return 0, err
			}
			body = bytes.NewReader(data)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, body)
	if err != nil {
		return 0, errors.New("invalid Home Assistant URL")
	}
	req.Header.Set("Content-Type", mime)
	if s.access != "" && strings.HasPrefix(path, "/api/") {
		req.Header.Set("Authorization", "Bearer "+s.access)
	}
	resp, err := transport.Do(req)
	if err != nil {
		return 0, fmt.Errorf("HA %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, fmt.Errorf("HA %s: HTTP %d", path, resp.StatusCode)
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("invalid HA response from %s", path)
		}
	}
	return resp.StatusCode, nil
}

func (s *session) pending(ctx context.Context) ([]string, error) {
	// A 404 means complete only once the unauthenticated API is reachable.
	if code, err := s.request(ctx, "/api/", nil, nil); code != 401 {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("HA unexpectedly accepts anonymous API requests")
	}
	var steps []struct {
		Step string
		Done bool
	}
	code, err := s.request(ctx, "/api/onboarding", nil, &steps)
	if code == 404 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(steps) == 0 {
		return nil, errors.New("empty HA onboarding status")
	}
	var remaining []string
	for _, step := range steps {
		if !step.Done {
			remaining = append(remaining, step.Step)
		}
	}
	return remaining, nil
}

func (s *session) login(ctx context.Context, username, password string) error {
	var flow struct {
		ID string `json:"flow_id"`
	}
	_, err := s.request(ctx, "/auth/login_flow", object{"client_id": s.clientID, "redirect_uri": s.clientID, "handler": []any{"homeassistant", nil}}, &flow)
	if err != nil {
		return err
	}
	if flow.ID == "" {
		return errors.New("HA did not start a login flow")
	}
	var response struct{ Result string }
	_, err = s.request(ctx, "/auth/login_flow/"+url.PathEscape(flow.ID), object{"client_id": s.clientID, "username": username, "password": password}, &response)
	if err != nil {
		return err
	}
	return s.exchange(ctx, response.Result)
}

func (s *session) exchange(ctx context.Context, code string) error {
	if code == "" {
		return errors.New("HA authentication failed")
	}
	var pair struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	_, err := s.request(ctx, "/auth/token", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {s.clientID}}, &pair)
	if err != nil {
		return err
	}
	if pair.Access == "" || pair.Refresh == "" {
		return errors.New("HA returned incomplete login credentials")
	}
	s.access, s.refresh = pair.Access, pair.Refresh
	return nil
}

func (s *session) logout(ctx context.Context) error {
	if s.refresh == "" {
		return nil
	}
	_, err := s.request(ctx, "/auth/token", url.Values{"action": {"revoke"}, "token": {s.refresh}}, nil)
	return err
}

type message struct {
	Type    string
	ID      int
	Success bool
	Result  json.RawMessage
	Error   struct{ Code string }
}

func receive(ctx context.Context, conn *websocket.Conn, kind string) (message, error) {
	var msg message
	_, data, err := conn.Read(ctx)
	if err != nil {
		return msg, errors.New("HA WebSocket read failed")
	}
	if json.Unmarshal(data, &msg) != nil || msg.Type != kind {
		return msg, fmt.Errorf("expected HA WebSocket %s", kind)
	}
	return msg, nil
}

func send(ctx context.Context, conn *websocket.Conn, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

type commandRequest interface {
	Command() string
	Message(id int) any
}

func (s *session) typedCommand(ctx context.Context, req commandRequest, out any) error {
	return s.call(ctx, req.Command(), req.Message(1), out)
}

func (s *session) command(ctx context.Context, kind string, args object, out any) error {
	if args == nil {
		args = object{}
	}
	args["type"], args["id"] = kind, 1
	return s.call(ctx, kind, args, out)
}

func (s *session) call(ctx context.Context, kind string, payload, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, s.base+"/api/websocket", &websocket.DialOptions{HTTPClient: transport})
	if err != nil {
		return fmt.Errorf("dial HA: %w", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	if _, err = receive(ctx, conn, "auth_required"); err != nil {
		return err
	}
	if err = send(ctx, conn, object{"type": "auth", "access_token": s.access}); err != nil {
		return err
	}
	if _, err = receive(ctx, conn, "auth_ok"); err != nil {
		return err
	}
	if err = send(ctx, conn, payload); err != nil {
		return err
	}
	msg, err := receive(ctx, conn, "result")
	if err != nil {
		return err
	}
	if msg.ID != 1 || !msg.Success {
		return fmt.Errorf("HA %s failed (%s)", kind, msg.Error.Code)
	}
	if out != nil && (string(msg.Result) == "null" || json.Unmarshal(msg.Result, out) != nil) {
		return fmt.Errorf("invalid HA %s result", kind)
	}
	return nil
}

type identity struct {
	ID    string
	Owner bool `json:"is_owner"`
}

func (s *session) current(ctx context.Context) (identity, error) {
	var user identity
	err := s.command(ctx, "auth/current_user", nil, &user)
	if err == nil && user.ID == "" {
		err = errors.New("HA returned no user ID")
	}
	return user, err
}
