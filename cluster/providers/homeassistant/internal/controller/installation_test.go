package controller

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
)

func TestUnreachableIsNotInvalid(t *testing.T) {
	for _, code := range []int{401, 403, 500, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
		e := external{owner: session{base: srv.URL}}
		valid, err := e.validToken(t.Context(), "existing", "reader", "client")
		srv.Close()
		if valid || (err == nil) != (code == 401) {
			t.Fatalf("HTTP %d: valid=%v, err=%v", code, valid, err)
		}
	}
}

func TestRejectsConflictingReader(t *testing.T) {
	a := account{ID: "user1", Username: "reader", Active: true}
	for _, users := range [][]account{
		{a, a},
		{{ID: "user2", Name: "reader", Username: "someone", Active: true}},
		{{ID: "user2", Username: "reader", Owner: true, Active: true}},
		{{ID: "user2", Username: "reader", System: true, Active: true}},
	} {
		if _, err := readerAccount(users, "reader", ""); err == nil {
			t.Fatal("expected conflicting identity to block credential changes")
		}
	}
}

func fakeWS(t *testing.T, handler func(string, object) any) session {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		var request object
		if err := wsjson.Write(ctx, conn, object{"type": "auth_required"}); err != nil {
			t.Error(err)
			return
		}
		if err := wsjson.Read(ctx, conn, &request); err != nil {
			t.Error(err)
			return
		}
		if request["type"] != "auth" {
			t.Error("missing authentication")
		}
		if err := wsjson.Write(ctx, conn, object{"type": "auth_ok"}); err != nil {
			t.Error(err)
			return
		}
		request = nil
		if err := wsjson.Read(ctx, conn, &request); err != nil {
			t.Error(err)
			return
		}
		result := handler(request["type"].(string), request)
		if err := wsjson.Write(ctx, conn, object{"id": 1, "type": "result", "success": true, "result": result}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return session{base: srv.URL, access: "test"}
}

func TestOwnerMismatch(t *testing.T) {
	for _, id := range []identity{{ID: "other", Owner: true}, {ID: "original"}} {
		e := external{owner: fakeWS(t, func(kind string, _ object) any {
			if kind != "auth/current_user" {
				t.Errorf("unexpected write: %s", kind)
			}
			return id
		})}
		obs := v1alpha1.InstallationObservation{OwnerID: "original"}
		err := e.verify(t.Context(), &obs)
		if err == nil || !strings.Contains(err.Error(), "OwnerMismatch") || obs.OwnerID != "original" {
			t.Fatalf("wrong owner accepted, err = %v", err)
		}
	}
}

func TestPendingHTTPAcrossRestart(t *testing.T) {
	desired := &v1alpha1.HTTPSettings{ServerHost: &[]string{"127.0.0.1"}, ServerPort: new(int32(8124)), LoginAttemptsThreshold: new(int32(-1))}
	config := object{"server_host": []string{"127.0.0.1"}, "server_port": 8124, "trusted_proxies": nil, "cors_allowed_origins": nil, "use_x_forwarded_for": false, "use_x_frame_options": false, "login_attempts_threshold": -1, "ip_ban_enabled": false, "ssl_profile": "intermediate_v6"}
	for _, state := range []string{"stable", "pending", "conflict", "mixed"} {
		t.Run(state, func(t *testing.T) {
			writes := make(chan string, 2)
			e := external{owner: fakeWS(t, func(kind string, args object) any {
				if kind != "http/config" {
					writes <- kind
					return nil
				}
				if state == "stable" {
					return object{"stable": config}
				}
				if state == "conflict" {
					return object{"stable": config, "pending": object{"server_port": 9000}, "active_config_type": "pending"}
				}
				stable := maps.Clone(config)
				stable["server_port"] = 8123
				if state == "mixed" {
					stable["ssl_profile"] = "other"
				}
				return object{"stable": stable, "pending": config, "active_config_type": "pending"}
			})}
			obs := &v1alpha1.InstallationObservation{}
			err := e.planHTTP(t.Context(), desired, obs)
			if len(writes) != 0 {
				t.Fatal("observation mutated HA")
			}
			if (err != nil) != (state == "conflict" || state == "mixed") {
				t.Fatalf("unexpected error %v", err)
			}
			if state == "pending" {
				if _, err := e.Update(t.Context(), nil); err != nil {
					t.Fatal(err)
				}
				if len(writes) != 1 || <-writes != "http/config/promote" {
					t.Fatal("did not promote matching pending config")
				}
			} else if e.apply != nil {
				t.Fatal("would overwrite matching or conflicting settings")
			}
		})
	}
}

func TestPartialConfiguration(t *testing.T) {
	e := external{}
	obs := &v1alpha1.InstallationObservation{}
	if err := e.planCore(t.Context(), &v1alpha1.Installation{}); err != nil {
		t.Fatal(err)
	}
	if err := e.planHTTP(t.Context(), &v1alpha1.HTTPSettings{}, obs); err != nil {
		t.Fatal(err)
	}
	if e.apply != nil {
		t.Fatal("empty settings planned a write")
	}
	writes := make(chan object, 1)
	e.owner = fakeWS(t, func(kind string, args object) any {
		switch kind {
		case "http/config":
			return object{"stable": object{"server_port": 8124, "ip_ban_enabled": true, "ssl_profile": "modern", "cors_allowed_origins": []any{"https://example.com"}}}
		case "http/config/configure":
			writes <- args["config"].(object)
		default:
			t.Errorf("unexpected call %s", kind)
		}
		return nil
	})
	desired := &v1alpha1.HTTPSettings{IPBanEnabled: new(false), CorsAllowedOrigins: &[]string{}}
	if err := e.planHTTP(t.Context(), desired, obs); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 0 {
		t.Fatal("Observe changed settings")
	}
	if _, err := e.Update(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-writes:
		if !matches(got, object{"ip_ban_enabled": false, "cors_allowed_origins": []any{}, "ssl_profile": "modern", "server_port": float64(8124)}) {
			t.Errorf("unexpected HTTP configuration: %#v", got)
		}
	default:
		t.Fatal("explicit false and empty array were ignored")
	}
}

func TestLeaveUnmanagedPendingHTTPAlone(t *testing.T) {
	e := external{owner: fakeWS(t, func(kind string, _ object) any {
		if kind != "http/config" {
			t.Errorf("unexpected command: %s", kind)
		}
		return object{"stable": object{"server_port": 8123, "ip_ban_enabled": true}, "pending": object{"server_port": 8888, "ip_ban_enabled": true}, "active_config_type": "pending"}
	})}
	obs := &v1alpha1.InstallationObservation{}
	err := e.planHTTP(t.Context(), &v1alpha1.HTTPSettings{IPBanEnabled: new(true)}, obs)
	if err != nil {
		t.Fatal(err)
	}
	if e.apply != nil {
		t.Fatalf("planned %v although only unmanaged port differs", obs.Drift)
	}
}

func TestInterruptedReaderCreationRequiresRecordedID(t *testing.T) {
	anonymous := account{ID: "unknown", Name: "reader", Active: true, Local: true, Groups: []string{readOnly}}
	if _, err := readerAccount([]account{anonymous}, "reader", ""); err == nil {
		t.Error("matched account without username or previously observed ID")
	}
	if got, err := readerAccount([]account{anonymous}, "reader", anonymous.ID); err != nil || got.ID != anonymous.ID {
		t.Errorf("failed to resume recorded reader: %v", err)
	}
}
