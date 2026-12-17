package proxmox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/plugin/plugintest"
	"github.com/vanvanni/plonkr/secret"
)

const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIC+GM0WIGi0SlsxPPcAtHYNB5cypqd7bB6ieb6JgS4Q+"
const definition = `node = "pve1"
vmid = 120
template = "local:vztmpl/ubuntu-26.04-standard.tar.zst"
cores = 2
memory = 2048
rootfs = { storage = "local-lvm", size = 16 }
network = { bridge = "vmbr0", ip = "dhcp" }
public_keys = ["` + publicKey + ` laptop"]
`

func decode(t *testing.T, source string) container {
	t.Helper()
	a, _ := Plugin().Action("lxc_create")
	d, err := plugintest.Decode(source, "web", a.Attributes, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := decodeContainer(d)
	if err != nil {
		t.Fatal(err)
	}
	return want
}

type fakeAPI struct {
	pin                string
	mu                 sync.Mutex
	config             map[string]any
	exists, running    bool
	resourceType, node string
	interfaces         any
	mutations          []string
	forms              []url.Values
	failure            string
	busy               bool
	pending            bool
	taskReads          int
}

func fixture(t *testing.T) (*fakeAPI, *client) {
	t.Helper()
	f := &fakeAPI{node: "pve1", resourceType: "lxc", config: map[string]any{}, mutations: []string{}, forms: []url.Values{}, interfaces: []any{}}
	s := httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(s.Close)
	pin := fmt.Sprintf("%x", sha256.Sum256(s.Certificate().Raw))
	f.pin = pin
	src := fmt.Sprintf("endpoint = %q\ntoken_id = \"plonkr@pve!deploy\"\ntoken_secret = \"test-secret\"\ntls_fingerprint = %q\n", s.URL, pin)
	d, err := plugintest.Decode(src, "proxmox", Plugin().Settings, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := configure(d)
	if err != nil {
		t.Fatal(err)
	}
	c.poll = time.Millisecond
	t.Cleanup(func() { c.http.CloseIdleConnections(); c.token.Clear() })
	return f, c
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "PVEAPIToken=plonkr@pve!deploy=test-secret" {
		http.Error(w, "bad auth", 401)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api2/json")
	if r.Method != "GET" {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		f.mutations = append(f.mutations, r.Method+" "+path)
		f.forms = append(f.forms, r.PostForm)
	}
	var data any
	switch {
	case path == "/cluster/resources":
		data = []any{}
		if f.exists {
			data = []any{map[string]any{"vmid": 120, "node": f.node, "type": f.resourceType}}
		}
	case strings.Contains(path, "/tasks/"):
		if strings.HasSuffix(path, "/log") {
			data = []any{map[string]any{"t": "WARN: fixture warning details"}}
			break
		}
		f.taskReads++
		exit := "OK"
		if f.failure != "" {
			exit = f.failure
		}
		status := "stopped"
		if f.busy {
			status = "running"
		}
		data = map[string]any{"status": status, "exitstatus": exit}
	case path == "/nodes/pve1/lxc" && r.Method == "POST":
		if f.exists {
			http.Error(w, "already exists", 500)
			return
		}
		f.exists = true
		f.config = map[string]any{
			"hostname": r.Form.Get("hostname"), "description": r.Form.Get("description"),
			"cores": 2, "memory": 2048, "rootfs": "local-lvm:vm-120-disk-0,size=16G",
			"net0":         r.Form.Get("net0") + ",hwaddr=AA:BB:CC:DD:EE:FF,firewall=1",
			"unprivileged": 1, "digest": "initial", "features": r.Form.Get("features"),
		}
		if r.Form.Has("onboot") {
			f.config["onboot"], _ = strconv.Atoi(r.Form.Get("onboot"))
		}
		data = "UPID:pve1:123:create:120:user:"
	case path == "/nodes/pve1/lxc/120/config" && r.Method == "GET":
		data = f.config
	case path == "/nodes/pve1/lxc/120/config" && r.Method == "PUT":
		if r.Form.Get("digest") != f.config["digest"] {
			http.Error(w, "digest mismatch", 409)
			return
		}
		if f.pending {
			break
		}
		for key, values := range r.PostForm {
			if key == "digest" {
				continue
			}
			var value any = values[0]
			if key == "memory" || key == "cores" || key == "onboot" {
				value, _ = strconv.Atoi(values[0])
			}
			f.config[key] = value
		}
		f.config["digest"] = "updated"
	case strings.HasSuffix(path, "/status/current"):
		status := "stopped"
		if f.running {
			status = "running"
		}
		data = map[string]any{"status": status}
	case strings.HasSuffix(path, "/status/start"):
		f.running = true
		data = "UPID:pve1:123:start:120:user:"
	case strings.HasSuffix(path, "/status/shutdown"):
		f.running = false
		data = "UPID:pve1:123:shutdown:120:user:"
	case path == "/nodes/pve1/lxc/120" && r.Method == "DELETE":
		f.exists = false
		data = "UPID:pve1:123:delete:120:user:"
	case strings.HasSuffix(path, "/interfaces"):
		data = f.interfaces
	default:
		http.Error(w, "unknown path "+path, 404)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func session(t *testing.T, f *fakeAPI, c *client) *plugin.Session {
	t.Helper()
	// Configure a fresh session with this fixture's HTTP client through the real descriptor.
	p := Plugin()
	source := fmt.Sprintf("endpoint = %q\ntoken_id = \"plonkr@pve!deploy\"\ntoken_secret = \"test-secret\"\ntls_fingerprint = %q\n", c.endpoint, f.pin)
	d, err := plugintest.Decode(source, "proxmox", p.Settings, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := p.Configure(d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func execute(t *testing.T, s *plugin.Session, want container, absent, dry bool, approve func(context.Context, plugin.Approval) error) error {
	t.Helper()
	return s.Execute(t.Context(), "lxc_create", want, absent, dry, io.Discard, nil, approve, plugin.Approval{Plugin: "proxmox", Definition: "web"})
}

func TestLifecycleAndDiscovery(t *testing.T) {
	f, c := fixture(t)
	want := decode(t, definition)
	s := session(t, f, c)
	if err := execute(t, s, want, false, true, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.mutations) != 0 {
		t.Fatal("dry run mutated API")
	}
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.mutations) != 2 || !f.running {
		t.Fatal(f.mutations)
	}
	form := f.forms[0]
	if form.Get("rootfs") != "local-lvm:16" || form.Get("ssh-public-keys") != publicKey ||
		form.Has("force") || form.Has("password") || form.Has("onboot") {
		t.Fatal(form)
	}
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.mutations) != 2 || s.Reason() != "no changes" {
		t.Fatal("repeat run was not idempotent")
	}
	if _, err := s.ResolveSSH(t.Context(), "lxc_create", want); err == nil || !strings.Contains(err.Error(), "DHCP") {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.interfaces = []any{
		map[string]any{"name": "lo", "inet": "127.0.0.1/8"},
		map[string]any{"name": "eth1", "inet": "10.9.9.9/24"},
		map[string]any{"name": "eth0", "inet": "192.168.1.120/24", "ip-addresses": []any{
			map[string]any{"ip-address": "fe80::1"}, map[string]any{"ip-address": "169.254.1.1"},
			map[string]any{"ip-address": "192.168.1.120"},
		}},
	}
	f.mu.Unlock()
	ssh, err := s.ResolveSSH(t.Context(), "lxc_create", want)
	if err != nil || ssh.Host != "192.168.1.120" || ssh.User != "root" {
		t.Fatalf("%+v %v", ssh, err)
	}
	changed := want
	changed.Memory = 4096
	changed.IP = "192.168.1.121/24"
	changed.Gateway = "192.168.1.1"
	if err := execute(t, s, changed, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.config["net0"].(string), "hwaddr=AA:BB:CC:DD:EE:FF") || !strings.Contains(f.config["net0"].(string), "firewall=1") {
		t.Fatal("lost unmanaged network options")
	}
	ssh, err = s.ResolveSSH(t.Context(), "lxc_create", changed)
	if err != nil || ssh.Host != "192.168.1.121" {
		t.Fatalf("%+v %v", ssh, err)
	}
	if err := execute(t, s, changed, true, false, nil); err == nil {
		t.Fatal("delete without approval")
	}
	before := len(f.mutations)
	approval := &plugintest.Approver{}
	if err := execute(t, s, changed, true, false, approval.Approve); err != nil {
		t.Fatal(err)
	}
	if f.exists || len(f.mutations) != before+2 || approval.Calls[0].Action != "delete" {
		t.Fatal(f.mutations, approval.Calls)
	}
	if err := execute(t, s, changed, true, false, nil); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkPasswordAndBootOptions(t *testing.T) {
	f, c := fixture(t)
	s := session(t, f, c)
	const password = "test+pass&word"
	source := strings.Replace(definition, `ip = "dhcp"`, `ip = "dhcp", name = "lan0", tag = 42`, 1)
	want := decode(t, source+"start = false\nstart_on_boot = true\nroot_password = "+strconv.Quote(password)+"\n")
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if f.running || len(f.forms) != 1 {
		t.Fatal("start = false should leave the new container stopped", f.mutations)
	}
	form := f.forms[0]
	if form.Get("onboot") != "1" || form.Get("password") != password ||
		form.Get("net0") != "bridge=vmbr0,ip=dhcp,name=lan0,tag=42" {
		t.Fatal("create did not send the requested boot, password and network options")
	}
	if strings.Contains(form.Get("description"), password) {
		t.Fatal("password was stored in the container description")
	}
	want.RootPassword = secret.New("changed-test-password")
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.forms) != 1 || s.Reason() != "no changes" {
		t.Fatal("password change should not update or replace an existing container")
	}

	f.mu.Lock()
	f.interfaces = []any{
		map[string]any{"name": "eth0", "inet": "10.0.0.5/24"},
		map[string]any{"name": "lan0", "inet": "192.168.42.10/24"},
	}
	f.mu.Unlock()
	// Omitting an existing tag or boot setting preserves it, even on update.
	want.Start, want.StartOnBoot, want.VLANTag = true, nil, nil
	want.Hostname = "web-updated"
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.forms) != 3 || !f.running || f.forms[1].Has("net0") || f.forms[1].Has("onboot") {
		t.Fatal("expected hostname update and start without touching net0 or boot", f.mutations)
	}
	ssh, err := s.ResolveSSH(t.Context(), "lxc_create", want)
	if err != nil || ssh.Host != "192.168.42.10" {
		t.Fatalf("custom DHCP device not used: %+v %v", ssh, err)
	}

	changed := decode(t, strings.Replace(definition, `ip = "dhcp"`, `ip = "dhcp", name = "lan1", tag = 0`, 1)+
		"start = false\nstart_on_boot = false\n")
	if _, err := s.ResolveSSH(t.Context(), "lxc_create", changed); err == nil || !strings.Contains(err.Error(), "network differs") {
		t.Fatal("SSH accepted unreconciled network changes", err)
	}
	if err := execute(t, s, changed, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.forms) != 4 || !f.running {
		t.Fatal("disabling boot startup must not stop a running container", f.mutations)
	}
	update := f.forms[3]
	net := parseOptions(update.Get("net0"))
	if net["name"] != "lan1" || net["tag"] != "" || net["firewall"] != "1" ||
		net["hwaddr"] != "AA:BB:CC:DD:EE:FF" || update.Get("onboot") != "0" ||
		update.Get("digest") != "updated" || update.Has("password") {
		t.Fatal("update did not clear the tag and boot flag while preserving other network options")
	}
	if err := execute(t, s, changed, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.forms) != 4 || s.Reason() != "no changes" {
		t.Fatal("updated container did not converge")
	}
}

func TestPasswordBearingTaskOutput(t *testing.T) {
	const password = "test+pass&word"
	want := decode(t, definition+"root_password = "+strconv.Quote(password)+"\nstart = false\n")
	t.Run("failure", func(t *testing.T) {
		f, c := fixture(t)
		f.failure = "fixture error containing " + password
		var out bytes.Buffer
		err := createContainer(t.Context(), plugin.Run[*client]{Client: c, Out: &out}, want)
		if err == nil || strings.Contains(err.Error()+out.String(), password) || !strings.Contains(err.Error(), "task log") {
			t.Fatal("password-bearing failure did not produce a safe diagnostic")
		}
	})
	t.Run("warning", func(t *testing.T) {
		f, c := fixture(t)
		f.failure = "WARNINGS: 1"
		var out bytes.Buffer
		err := createContainer(t.Context(), plugin.Run[*client]{Client: c, Out: &out}, want)
		if err != nil || !strings.Contains(out.String(), "WARNINGS: 1") || strings.Contains(out.String(), "fixture warning details") {
			t.Fatal("password-bearing warning did not produce a safe diagnostic")
		}
	})
}

func TestReplacementAndIdentity(t *testing.T) {
	for _, kind := range []string{"template", "keys", "disk", "foreign", "vm", "node", "changed"} {
		t.Run(kind, func(t *testing.T) {
			f, c := fixture(t)
			want := decode(t, definition)
			s := session(t, f, c)
			if err := execute(t, s, want, false, false, nil); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			switch kind {
			case "template":
				want.Template = "local:vztmpl/other.tar.zst"
			case "keys":
				want.KeysHash = strings.Repeat("a", 64)
			case "disk":
				want.Size = 32
			case "foreign":
				f.config["description"] = "Someone else's container"
			case "vm":
				f.resourceType = "qemu"
			case "node":
				f.node = "pve2"
			}
			f.mu.Unlock()
			if kind == "changed" {
				have, _, err := readContainer(t.Context(), plugin.Run[*client]{Client: c}, want)
				if err != nil {
					t.Fatal(err)
				}
				f.mu.Lock()
				f.config["digest"] = "concurrent"
				f.mu.Unlock()
				if err := deleteContainer(t.Context(), plugin.Run[*client]{Client: c}, have); err == nil {
					t.Fatal("deleted changed object")
				}
			} else if err := execute(t, s, want, false, false, nil); err == nil {
				t.Fatal("modified object without approval or identity")
			}
			if len(f.mutations) != 2 {
				t.Fatal(f.mutations)
			}
		})
	}
}

func TestStartAndFailedTask(t *testing.T) {
	f, c := fixture(t)
	want := decode(t, definition)
	want.Start = false
	s := session(t, f, c)
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if f.running || len(f.mutations) != 1 {
		t.Fatal(f.mutations)
	}
	want.Start = true
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if !f.running || len(f.mutations) != 2 {
		t.Fatal(f.mutations)
	}
	f2, c2 := fixture(t)
	f2.failure = "template extraction failed"
	if err := execute(t, session(t, f2, c2), want, false, false, nil); err == nil || !strings.Contains(err.Error(), "template extraction failed") {
		t.Fatal(err)
	}
	if len(f2.mutations) != 1 {
		t.Fatal("started after failed create")
	}
	f3, c3 := fixture(t)
	f3.busy = true
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := createContainer(ctx, plugin.Run[*client]{Client: c3}, want)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	// Cancellation can return before the server's handler has unwound.
	f3.mu.Lock()
	reads, mutations := f3.taskReads, len(f3.mutations)
	f3.mu.Unlock()
	if reads == 0 || mutations != 1 {
		t.Fatal("task not polled or mutation retried")
	}
}

func TestTaskWarnings(t *testing.T) {
	for _, exit := range []string{"WARNINGS: 1", "WARNINGS: 42", "WARNINGS: error", "WARNINGS: 1; failed"} {
		t.Run(exit, func(t *testing.T) {
			f, c := fixture(t)
			f.failure = exit
			var out bytes.Buffer
			err := createContainer(t.Context(), plugin.Run[*client]{Client: c, Out: &out}, decode(t, definition))
			valid := exit == "WARNINGS: 1" || exit == "WARNINGS: 42"
			if !valid {
				if err == nil || f.running {
					t.Fatal("invalid warning status accepted", err)
				}
				return
			}
			if err != nil || !f.running {
				t.Fatal("warning-only task did not continue to start", err)
			}
			if !strings.Contains(out.String(), exit) || !strings.Contains(out.String(), "fixture warning details") {
				t.Fatal("warning or details hidden", out.String())
			}
		})
	}
}

func TestValidation(t *testing.T) {
	for _, change := range []struct{ from, to string }{
		{`vmid = 120`, `vmid = 99`}, {`cores = 2`, `cores = 0`},
		{`memory = 2048`, `memory = 1`}, {`size = 16`, `size = -1`},
		{`storage = "local-lvm"`, `storage = "local,evil=1"`},
		{`bridge = "vmbr0"`, `bridge = "vmbr0,gw=x"`},
		{`ip = "dhcp"`, `ip = "dhcp", gateway = "10.0.0.1"`},
		{`ip = "dhcp"`, `ip = "127.0.0.1/8"`},
		{`ip = "dhcp"`, `ip = "192.168.1.2"`},
		{`ip = "dhcp"`, `ip = "dhcp", typo = true`},
		{`ip = "dhcp"`, `ip = "dhcp", name = "lan0,tag=5"`},
		{`ip = "dhcp"`, `ip = "dhcp", name = "1234567890123456"`},
		{`ip = "dhcp"`, `ip = "dhcp", name = "lo"`},
		{`ip = "dhcp"`, `ip = "dhcp", tag = -1`},
		{`ip = "dhcp"`, `ip = "dhcp", tag = 4095`},
		{`ip = "dhcp"`, `ip = "dhcp", tag = 1.5`},
		{`ip = "dhcp"`, `ip = "dhcp", tag = "42"`},
		{"vmid = 120", "vmid = 120\nstart_on_boot = 1"},
		{"vmid = 120", "vmid = 120\nroot_password = 12345"},
		{"vmid = 120", "vmid = 120\nroot_password = \"abc\""},
		{"vmid = 120", "vmid = 120\nroot_password = \"hello\\nworld\""},
		{`size = 16`, `size = 16, typo = true`},
		{publicKey, `invalid-key`},
		{`node = "pve1"`, `node = "../pve1"`},
		{`template = "local:vztmpl/ubuntu-26.04-standard.tar.zst"`, `template = "local:vztmpl/../bad.tar.zst"`},
	} {
		t.Run(change.to, func(t *testing.T) {
			a, _ := Plugin().Action("lxc_create")
			d, err := plugintest.Decode(strings.Replace(definition, change.from, change.to, 1), "web", a.Attributes, nil, nil)
			if err == nil {
				_, err = decodeContainer(d)
			}
			if err == nil {
				t.Fatal("accepted invalid definition")
			}
		})
	}
}

func TestClientBoundaries(t *testing.T) {
	t.Run("API denial", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "private API response body", http.StatusForbidden)
		}))
		defer s.Close()
		c := &client{endpoint: s.URL, http: s.Client(), token: secret.New("token")}
		err := c.request(t.Context(), "GET", "/nodes", nil, nil)
		if err == nil || !strings.Contains(err.Error(), "GET /nodes: HTTP 403 Forbidden") ||
			!strings.Contains(err.Error(), "API token has permission") || strings.Contains(err.Error(), "private API response body") {
			t.Fatalf("API denial diagnostic = %v", err)
		}
	})
	for _, response := range []string{`{}`, `{"data":`, strings.Repeat("x", (2<<20)+1)} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, response) }))
		c := &client{endpoint: s.URL, http: s.Client(), token: secret.New("token")}
		if err := c.request(t.Context(), "GET", "/", nil, nil); err == nil {
			t.Fatal("accepted invalid response")
		}
		s.Close()
	}
	for _, endpoint := range []string{"http://host", "https://user:pass@host", "https://host/?secret=1", "https://host/other", "https://host/#x"} {
		d, err := plugintest.Decode(fmt.Sprintf("endpoint = %q\ntoken_id = \"user@pve!deploy\"\ntoken_secret = \"token\"\n", endpoint), "proxmox", Plugin().Settings, nil, nil)
		if err == nil {
			_, err = configure(d)
		}
		if err == nil {
			t.Fatal("accepted endpoint", endpoint)
		}
	}
	_, c := fixture(t)
	if err := c.request(t.Context(), "GET", "/cluster/resources", nil, nil); err != nil {
		t.Fatal(err)
	}
	c.http.Transport.(*http.Transport).TLSClientConfig.VerifyConnection = nil
	c.http.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify = false
	c.http.CloseIdleConnections()
	if err := c.request(t.Context(), "GET", "/cluster/resources", nil, nil); err == nil {
		t.Fatal("accepted untrusted CA")
	}
}

func TestFingerprintAndRedirect(t *testing.T) {
	_, c := fixture(t)
	for _, pin := range []string{strings.Repeat("00", 32), "invalid"} {
		d, err := plugintest.Decode(fmt.Sprintf(
			"endpoint = %q\ntoken_id = \"plonkr@pve!deploy\"\ntoken_secret = \"test-secret\"\ntls_fingerprint = %q\n",
			c.endpoint, pin,
		), "proxmox", Plugin().Settings, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		bad, err := configure(d)
		if err == nil {
			ctx := plugin.WithTLSApproval(t.Context(), func(context.Context, string, string) error {
				t.Fatal("explicit certificate pin offered an override")
				return nil
			})
			err = bad.request(ctx, "GET", "/cluster/resources", nil, nil)
			bad.http.CloseIdleConnections()
		}
		if err == nil {
			t.Fatal("accepted invalid or mismatched fingerprint")
		}
	}
	var leaked bool
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = true
	}))
	defer destination.Close()
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	c.endpoint = source.URL
	// Retain the production redirect policy while trusting just this TLS test server.
	c.http.Transport = source.Client().Transport
	if err := c.request(t.Context(), "GET", "/", nil, nil); err == nil {
		t.Fatal("accepted redirect")
	}
	if leaked {
		t.Fatal("followed redirect with API credentials")
	}
}

func TestApprovedReplacementAndPendingUpdate(t *testing.T) {
	f, c := fixture(t)
	want := decode(t, definition)
	s := session(t, f, c)
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	want.Template = "local:vztmpl/updated.tar.zst"
	a := &plugintest.Approver{}
	if err := execute(t, s, want, false, false, a.Approve); err != nil {
		t.Fatal(err)
	}
	if len(a.Calls) != 1 || a.Calls[0].Action != "replace" || len(f.mutations) != 6 {
		t.Fatal(a.Calls, f.mutations)
	}
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.pending = true
	f.mu.Unlock()
	want.Memory = 4096
	if err := execute(t, s, want, false, false, nil); err == nil || !strings.Contains(err.Error(), "restart") {
		t.Fatal("pending config reported as applied", err)
	}
}

func TestAmbiguousAddressesAndReadFailures(t *testing.T) {
	f, c := fixture(t)
	want := decode(t, definition)
	s := session(t, f, c)
	if err := execute(t, s, want, false, false, nil); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.interfaces = []any{map[string]any{"name": "eth0", "ip-addresses": []any{
		map[string]any{"ip-address": "10.0.0.1"}, map[string]any{"ip-address": "10.0.0.2"},
	}}}
	f.mu.Unlock()
	if _, err := s.ResolveSSH(t.Context(), "lxc_create", want); err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.config["lock"] = "create"
	f.mu.Unlock()
	if err := execute(t, s, want, false, false, nil); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatal(err)
	}
	if len(f.mutations) != 2 {
		t.Fatal("changed locked container")
	}
}
