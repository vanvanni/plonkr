package profile_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/plugins"
	"github.com/vanvanni/plonkr/profile"
	"github.com/zclconf/go-cty/cty"
)

func TestReadFileProxmoxPublicKeys(t *testing.T) {
	dir := t.TempDir()
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIC+GM0WIGi0SlsxPPcAtHYNB5cypqd7bB6ieb6JgS4Q+ test\r\n"
	if err := os.WriteFile(filepath.Join(dir, "id_ed25519.pub"), []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	source := `plugin "proxmox" {
 endpoint = "https://pve.example.test:8006"
 token_id = "plonkr@pve!deploy"
 token_secret = "synthetic-test-secret"
}
proxmox "web" {
 action = "lxc_create"
 node = "pve1"
 vmid = 120
 template = "local:vztmpl/ubuntu.tar.zst"
 cores = 2
 memory = 1024
 rootfs = {storage = "local-lvm", size = 8}
 network = {bridge = "vmbr0", ip = "dhcp"}
 public_keys = [read_file("${plonk.ssh_dir}/id_ed25519.pub")]
}
tasks {
 task "Create" {
  order = 1
  setup = [proxmox("web")]
 }
}`
	p, err := profile.Prepare([]byte(source), "test.hcl", dir, plugins.All())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.BindVariables(nil, map[string]cty.Value{"ssh_dir": cty.StringVal(filepath.ToSlash(dir))})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if _, ok := plan.Definitions["proxmox"]["web"]; !ok {
		t.Fatal("public key file was not accepted by Proxmox decoder")
	}
	wrongDir := filepath.ToSlash(filepath.Join(dir, "wrong-ssh-dir"))
	_, err = p.BindVariables(nil, map[string]cty.Value{"ssh_dir": cty.StringVal(wrongDir)})
	if err == nil {
		t.Fatal("expected missing public key error")
	}
	for _, want := range []string{"test.hcl:", "public_keys", "read_file(", "file does not exist", "Check plonk.ssh_dir"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q is missing %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "wrong-ssh-dir") {
		t.Errorf("error exposed the private variable value: %v", err)
	}
	badType := strings.Replace(source, `size = 8`, `size = "large"`, 1)
	p, err = profile.Prepare([]byte(badType), "test.hcl", dir, plugins.All())
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.BindVariables(nil, map[string]cty.Value{"ssh_dir": cty.StringVal(filepath.ToSlash(dir))})
	if err == nil || !strings.Contains(err.Error(), "rootfs.size must be an integer") {
		t.Errorf("nested attribute diagnostic = %v", err)
	}
}

func TestReadFilePluginBinding(t *testing.T) {
	dir := t.TempDir()
	keyDir := t.TempDir()
	const content = "controller file content\r\n"
	if err := os.WriteFile(filepath.Join(keyDir, "id_rsa.pub"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	source := pluginSettings + `fake "web" {
 action = "ping"
 value = read_file("${plonk.ssh_dir}/id_rsa.pub")
}
fake "db" {
 action = "ping"
 value = read_file("missing-unused-file")
}
tasks {
 task "Create" {
  order = 1
  setup = [fake("web")]
 }
}`
	p, err := profile.Prepare([]byte(source), "test.pnk", dir, fakeSet(t, &fakeState{}))
	if err != nil {
		t.Fatal(err)
	}
	names, _, err := p.VariableNeeds(nil, nil, nil)
	if err != nil || !reflect.DeepEqual(names, []string{"ssh_dir"}) {
		t.Fatal(names, err)
	}
	plan, err := p.BindVariables(nil, map[string]cty.Value{"ssh_dir": cty.StringVal(filepath.ToSlash(keyDir))})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if plan.Definitions["fake"]["web"].Value != content {
		t.Fatal("file bytes were changed")
	}
	if !reflect.DeepEqual(plan.Definitions["fake"]["web"].Sensitive, []string{"value"}) {
		t.Fatal("file-backed attribute not marked sensitive")
	}
	if strings.Contains(plan.Secrets.Text(content), "controller file content") {
		t.Fatal("file contents were not redacted")
	}
	inactive, err := p.BindVariables(nil, nil, map[string]bool{}, map[string]bool{"Create": true})
	if err != nil {
		t.Fatal("bypassed files should not be read:", err)
	}
	defer inactive.ClosePlugins()
}

func TestReadFileRelativeAndUnsafeTargets(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string][]byte{
		"valid": []byte("text\n"), "contains-nul": {0}, "invalid-utf8": {0xff},
		"large": []byte(strings.Repeat("x", (64<<10)+1)),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for target, want := range map[string]string{
		"valid": "", "contains-nul": "UTF-8 without NUL", "invalid-utf8": "UTF-8 without NUL",
		"large": "64 KiB limit", "missing": "file does not exist", ".": "must be a regular file",
		"../outside": "relative to setup root", ".stignore": "refusing Syncthing metadata path",
	} {
		t.Run(target, func(t *testing.T) {
			source := pluginSettings + fmt.Sprintf("fake \"web\" {\n action = \"ping\"\n value = read_file(%q)\n}\n", target) +
				strings.ReplaceAll(pluginTasks, `fake("web", "db")`, `fake("web")`)
			p, err := profile.Prepare([]byte(source), "test.hcl", dir, fakeSet(t, &fakeState{}))
			if err != nil {
				t.Fatal("preparation must not read files:", err)
			}
			plan, err := p.Bind(nil)
			if target != "valid" {
				if err == nil {
					plan.ClosePlugins()
					t.Fatal("unsafe target accepted")
				}
				if !strings.Contains(err.Error(), fmt.Sprintf("read_file(%q) relative to setup root", target)) || !strings.Contains(err.Error(), want) {
					t.Errorf("error %q must identify the target and explain %q", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer plan.ClosePlugins()
			if plan.Definitions["fake"]["web"].Value != "text\n" {
				t.Fatal("relative path did not resolve from setup root")
			}
		})
	}
}

func TestReadFileInvalidCalls(t *testing.T) {
	for _, expr := range []string{`read_file()`, `read_file("a", "b")`, `read_file(null)`, `read_file({})`, `read_file(plonk.ssh_dir + "/key")`} {
		source := pluginSettings + "fake \"web\" {\n action = \"ping\"\n value = " + expr + "\n}\n"
		if _, err := profile.Prepare([]byte(source), "test.hcl", t.TempDir(), fakeSet(t, &fakeState{})); err == nil {
			t.Fatalf("accepted %s", expr)
		}
	}
}

func TestPluginChecksPreserveUnknownVariableTypes(t *testing.T) {
	source := pluginSettings + `fake "web" {
 action = "ping"
 value = "count=${plonk.count + 1}"
}
` + strings.ReplaceAll(pluginTasks, `fake("web", "db")`, `fake("web")`)
	p, err := profile.Prepare([]byte(source), "test.hcl", t.TempDir(), fakeSet(t, &fakeState{}))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.BindVariables(nil, map[string]cty.Value{"count": cty.NumberIntVal(41)})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.ClosePlugins()
	if plan.Definitions["fake"]["web"].Value != "count=42" {
		t.Fatal("numeric variable expression changed")
	}
}
