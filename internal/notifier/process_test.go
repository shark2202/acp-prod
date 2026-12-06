package notifier

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"acpprod/internal/ports"
)

const processHelperArg = "notifier-process-helper"

// TestProcessHelper is the real child process the process-form tests spawn. It
// uses the re-exec pattern (the test binary runs itself) so the test needs no
// external helper binary.
func TestProcessHelper(t *testing.T) {
	if !hasProcessArg(processHelperArg) {
		return
	}
	capture := processArgValue("capture=")
	envFile := processArgValue("envfile=")
	reply := hasProcessArg("reply=1")
	crash := hasProcessArg("crash=1")
	ignoreStop := hasProcessArg("ignore-stop=1")
	hangSend := hasProcessArg("hang-send=1")
	noHello := hasProcessArg("no-hello=1")
	badHello := hasProcessArg("bad-hello=1")

	if envFile != "" {
		probe := os.Getenv("NOTIFIER_ALLOWED") + "|" + os.Getenv("NOTIFIER_SECRET")
		_ = os.WriteFile(envFile, []byte(probe), 0o600)
	}

	var writeMu sync.Mutex
	out := bufio.NewWriter(os.Stdout)
	enc := func(v any) {
		writeMu.Lock()
		defer writeMu.Unlock()
		b, _ := json.Marshal(v)
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}
	replied := false
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), processMaxLine)
	for sc.Scan() {
		var req rpcRequest
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "hello":
			if noHello {
				continue // no response: the host must fail the bounded handshake
			}
			proto := processProtocol
			if badHello {
				proto = "acp-sentinel-notifier/0"
			}
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawJSON(map[string]any{
				"protocol":     proto,
				"capabilities": map[string]any{"inbound": true, "outbound": true},
			})})
		case "send":
			if crash {
				os.Exit(7)
			}
			if hangSend {
				time.Sleep(10 * time.Second)
				continue
			}
			env, _ := req.Params.(map[string]any)
			if env == nil {
				continue
			}
			if capture != "" {
				raw, _ := json.Marshal(env)
				_ = os.WriteFile(capture, raw, 0o600)
			}
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawJSON(map[string]any{
				"id": "proc_receipt", "status": "delivered",
			})})
			if reply && !replied {
				replied = true
				token, _ := env["reply_token"].(string)
				go func() {
					// Let the Kernel finish its fan-out bookkeeping before the
					// inbound reply arrives.
					time.Sleep(100 * time.Millisecond)
					enc(rpcResponse{JSONRPC: "2.0", Method: "reply", Params: rawJSON(map[string]any{
						"reply_token": token, "text": "process says yes", "by": "human",
					})})
				}()
			}
		case "health":
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawJSON(ports.ModuleHealth{Status: "healthy"})})
		case "stop":
			if ignoreStop {
				time.Sleep(10 * time.Second)
				continue
			}
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawJSON(map[string]any{})})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func rawJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func hasProcessArg(want string) bool {
	for _, a := range os.Args {
		if a == want {
			return true
		}
	}
	return false
}

func processArgValue(prefix string) string {
	for _, a := range os.Args {
		if len(a) > len(prefix) && a[:len(prefix)] == prefix {
			return a[len(prefix):]
		}
	}
	return ""
}

func processHelperArgv(extra ...string) []string {
	base := []string{os.Args[0], "-test.run=^TestProcessHelper$", "--", processHelperArg}
	return append(base, extra...)
}

func testProcessSpec(argv []string, envAllow ...string) ports.PluginSpec {
	cfg := map[string]any{}
	if len(envAllow) > 0 {
		cfg["env_allow"] = envAllow
	}
	return ports.PluginSpec{
		Key: "proc.test", Kind: "notifier", Integration: "process",
		Version: "1.0.0", Entrypoint: argv, Config: cfg,
	}
}

// A child must complete the hello handshake before Start succeeds. A silent
// child fails the bounded handshake and is killed: no send can be attempted to
// a transport that never confirmed the protocol and both directions.
func testProcessStartRequiresHello(t *testing.T) {
	for _, extra := range []string{"no-hello=1", "bad-hello=1"} {
		proc := NewProcess(testProcessSpec(processHelperArgv(extra), "PATH", "HOME", "TMPDIR"), ProcessOptions{
			HelloTimeout: 200 * time.Millisecond,
		})
		err := proc.Start(context.Background())
		var pe *ports.Error
		if !errors.As(err, &pe) || pe.Code != "notifier_protocol_error" {
			t.Fatalf("%s: start err=%v want notifier_protocol_error", extra, err)
		}
		if proc.Alive() {
			t.Fatalf("%s: child still alive after failed hello", extra)
		}
		_ = proc.Stop(context.Background())
	}
}

// A process notifier delivers the same envelope as the in-process outlets and
// forwards an inbound reply to the sink with only the opaque token (K2); the
// child never sees a session id.
func TestProcessNotifierSendAndReply_K2(t *testing.T) {
	t.Run("requires_hello", testProcessStartRequiresHello)
	capturePath := t.TempDir() + "/envelope.json"
	replies := make(chan ports.Reply, 1)
	spec := testProcessSpec(processHelperArgv("capture="+capturePath, "reply=1"), "PATH", "HOME", "TMPDIR")
	proc := NewProcess(spec, ProcessOptions{
		SendTimeout: 2 * time.Second,
		ReplySink: func(_ context.Context, r ports.Reply) error {
			replies <- r
			return nil
		},
	})
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer proc.Stop(context.Background())

	rc, err := proc.Send(context.Background(), envelope("proc.test"))
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if rc.ID != "proc_receipt" || rc.Status != "delivered" {
		t.Fatalf("receipt=%+v want proc_receipt/delivered", rc)
	}

	raw, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read captured envelope: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode captured envelope: %v", err)
	}
	if got["escalation_id"] != "esc_1" || got["reply_token"] != "rt_1" || got["channel"] != "proc.test" {
		t.Fatalf("K2: child saw %v want escalation/token/channel", got)
	}
	if _, leaked := got["session_id"]; leaked {
		t.Fatalf("K2: child envelope carries session_id: %s", raw)
	}
	for k := range got {
		if k == "session" || len(k) > 7 && k[:8] == "session_" {
			t.Fatalf("K2: child envelope carries %q: %s", k, raw)
		}
	}
	select {
	case r := <-replies:
		if r.Token != "rt_1" || r.Text != "process says yes" || r.By != "human" {
			t.Fatalf("sink reply=%+v want token/text/by", r)
		}
		if r.SessionID != "" || r.EscalationID != "" {
			t.Fatalf("K4: process reply leaked Kernel identity: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("inbound process reply did not reach the ReplySink")
	}
}

// The child environment is the declared allowlist, and the secret variable is
// absent when it is not declared (fail-closed; PL3 for the notifier form).
func TestProcessNotifierEnvAllowlist(t *testing.T) {
	envPath := t.TempDir() + "/env.txt"
	t.Setenv("NOTIFIER_ALLOWED", "yes")
	t.Setenv("NOTIFIER_SECRET", "do-not-leak")
	spec := testProcessSpec(processHelperArgv("envfile="+envPath), "NOTIFIER_ALLOWED")
	proc := NewProcess(spec, ProcessOptions{SendTimeout: 2 * time.Second})
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer proc.Stop(context.Background())
	if _, err := proc.Send(context.Background(), envelope("proc.test")); err != nil {
		t.Fatalf("send: %v", err)
	}
	raw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read env probe: %v", err)
	}
	if string(raw) != "yes|" {
		t.Fatalf("child env=%q want only NOTIFIER_ALLOWED (secret must be absent)", raw)
	}
}

// Stop is bounded and always kills the child, even when it ignores the stop
// request.
func TestProcessNotifierStopKillsChild(t *testing.T) {
	spec := testProcessSpec(processHelperArgv("ignore-stop=1"), "PATH", "HOME", "TMPDIR")
	proc := NewProcess(spec, ProcessOptions{
		SendTimeout: 2 * time.Second, StopTimeout: 100 * time.Millisecond,
	})
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	proc.mu.Lock()
	pid := 0
	if proc.cmd != nil && proc.cmd.Process != nil {
		pid = proc.cmd.Process.Pid
	}
	proc.mu.Unlock()
	if pid == 0 {
		t.Fatal("child pid not recorded")
	}
	if err := proc.Stop(context.Background()); err == nil {
		t.Fatal("stop of a hung child must report the bounded timeout")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("child pid %d is still alive after Stop", pid)
}

// A crash fails only that notifier; the builtin inbox keeps delivering through
// the same registry.
func TestProcessNotifierCrashIsolatedFromBuiltin(t *testing.T) {
	inbox := false
	reg := NewBuiltinRegistry(Options{Inbox: func(context.Context, ports.NotificationEnvelope) error {
		inbox = true
		return nil
	}})
	proc := NewProcess(testProcessSpec(processHelperArgv("crash=1"), "PATH", "HOME", "TMPDIR"),
		ProcessOptions{SendTimeout: 500 * time.Millisecond})
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := reg.Register("proc.bad", proc); err != nil {
		t.Fatalf("register: %v", err)
	}
	defer proc.Stop(context.Background())

	if _, err := reg.Send(context.Background(), envelope("proc.bad")); err == nil {
		t.Fatal("crashed process notifier must return an error")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		h, _ := proc.Health(context.Background())
		if h.Status == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("health=%+v want failed after crash", h)
		}
		time.Sleep(10 * time.Millisecond)
	}
	rc, err := reg.Send(context.Background(), envelope("inbox"))
	if err != nil || rc.Status != "delivered" || !inbox {
		t.Fatalf("builtin after process crash: rc=%+v err=%v inbox=%v", rc, err, inbox)
	}
}

// Send is bounded: a child that never answers cannot wedge the Kernel.
func TestProcessNotifierSendTimeout(t *testing.T) {
	proc := NewProcess(testProcessSpec(processHelperArgv("hang-send=1"), "PATH", "HOME", "TMPDIR"),
		ProcessOptions{SendTimeout: 100 * time.Millisecond, StopTimeout: 100 * time.Millisecond})
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer proc.Stop(context.Background())
	start := time.Now()
	_, err := proc.Send(context.Background(), envelope("proc.test"))
	if err == nil {
		t.Fatal("send to a hung child must time out")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("send timeout not bounded: %v", elapsed)
	}
}
