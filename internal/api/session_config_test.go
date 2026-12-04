package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

type configCaptureSupervisor struct {
	ports.Supervisor
	sessionID string
	configID  string
	value     any
	result    ports.ConfigOptionResult
	err       error
}

func (c *configCaptureSupervisor) SessionScope(context.Context, string) (ports.EnvScope, bool) {
	return ports.EnvScope{WorkspaceID: "ws_1", EnvironmentID: "env_1"}, true
}

func (c *configCaptureSupervisor) SetConfigOption(_ context.Context, sessionID, configID string, value any) (ports.ConfigOptionResult, error) {
	c.sessionID = sessionID
	c.configID = configID
	c.value = value
	return c.result, c.err
}

func newConfigTestServer(t *testing.T, sup *configCaptureSupervisor) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(NewServer(Deps{
		Supervisor:    sup,
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": testPrincipal()}},
	}).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func patchSessionConfig(t *testing.T, srv *httptest.Server, sid, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPatch, srv.URL+"/v1/sessions/"+sid+"/config", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestSetSessionConfigForwardsOption(t *testing.T) {
	sup := &configCaptureSupervisor{result: ports.ConfigOptionResult{ConfigOptions: []map[string]any{
		{"configId": "model", "currentValue": "fake-large"},
	}}}
	srv := newConfigTestServer(t, sup)

	resp := patchSessionConfig(t, srv, "sess_1", `{"config_id":"model","value":"fake-large"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	if sup.sessionID != "sess_1" || sup.configID != "model" || sup.value != "fake-large" {
		t.Fatalf("forwarded (%q, %q, %#v)", sup.sessionID, sup.configID, sup.value)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["config_id"] != "model" || out["value"] != "fake-large" {
		t.Fatalf("response=%v", out)
	}
	options, _ := out["config_options"].([]any)
	if len(options) != 1 {
		t.Fatalf("config_options=%v", out["config_options"])
	}
}

func TestSetSessionConfigRejectsInvalidBody(t *testing.T) {
	sup := &configCaptureSupervisor{}
	srv := newConfigTestServer(t, sup)

	for name, body := range map[string]string{
		"missing config_id": `{"value":"x"}`,
		"missing value":     `{"config_id":"model"}`,
		"null value":        `{"config_id":"model","value":null}`,
		"object value":      `{"config_id":"model","value":{"x":1}}`,
	} {
		resp := patchSessionConfig(t, srv, "sess_1", body)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			resp.Body.Close()
			t.Fatalf("%s: status=%d want 422", name, resp.StatusCode)
		}
		resp.Body.Close()
	}
	if sup.configID != "" {
		t.Fatalf("invalid request reached supervisor: %q", sup.configID)
	}
}

func TestSetSessionConfigMapsUnsupportedOption(t *testing.T) {
	sup := &configCaptureSupervisor{err: &ports.Error{
		Code: "config_option_unsupported", Message: "agent rejected the config option", HTTPStatus: http.StatusUnprocessableEntity,
	}}
	srv := newConfigTestServer(t, sup)

	resp := patchSessionConfig(t, srv, "sess_1", `{"config_id":"nope","value":"x"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d want 422", resp.StatusCode)
	}
	var problem map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatal(err)
	}
	if problem["code"] != "config_option_unsupported" {
		t.Fatalf("problem=%v", problem)
	}
}
