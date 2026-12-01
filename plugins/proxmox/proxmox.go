package proxmox

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/vanvanni/plonkr/plugin"
	"golang.org/x/crypto/ssh"
)

var (
	nodePattern     = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	storagePattern  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
	bridgePattern   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$`)
	tokenIDPattern  = regexp.MustCompile(`^[a-zA-Z0-9_.-]+@[a-zA-Z0-9_.-]+![a-zA-Z0-9_.-]+$`)
	templatePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*:vztmpl/[a-zA-Z0-9][a-zA-Z0-9_.+-]*$`)
)

type container struct {
	Label, Node, Hostname, Template string
	VMID, Cores, Memory             int
	Storage                         string
	Size                            int
	Bridge, IP, Gateway             string
	PublicKeys                      []string
	KeysHash                        string
	Unprivileged, Start, Nesting    bool
	// Observed values used for guarded updates, not user-facing settings.
	Digest, NetConfig, Features, Description string
	Running                                  bool
}

// Plugin registers lxc_create as a managed object, retaining repeat-run and approval semantics.
func Plugin() plugin.Plugin {
	return plugin.New(plugin.Spec[*client]{
		Name: "proxmox", Summary: "Create and configure Proxmox VE LXC containers.",
		Settings: []plugin.Attribute{
			{Name: "endpoint", Required: true}, {Name: "token_id", Required: true},
			{Name: "token_secret", Required: true, Sensitive: true},
			{Name: "tls_fingerprint"}, {Name: "timeout"},
		},
		Configure: configure,
		Close:     func(c *client) error { c.http.CloseIdleConnections(); c.token.Clear(); return nil },
		Objects: []plugin.Object[*client]{plugin.NewObject(plugin.ObjectSpec[*client, container]{
			Name: "lxc_create",
			Attributes: []plugin.Attribute{
				{Name: "node", Required: true, Static: true}, {Name: "vmid", Required: true, Static: true},
				{Name: "hostname"}, {Name: "template", Required: true, Replace: true},
				{Name: "cores", Required: true}, {Name: "memory", Required: true},
				{Name: "rootfs", Required: true, Replace: true}, {Name: "network", Required: true},
				{Name: "public_keys", Required: true, Replace: true}, {Name: "unprivileged", Replace: true},
				{Name: "start"}, {Name: "nesting"},
			},
			Decode: decodeContainer, Read: readContainer, Create: createContainer,
			Update: updateContainer, Delete: deleteContainer, Diff: diffContainer, SSH: resolveSSH,
		})},
	})
}

func decodeContainer(d *plugin.Decoder) (container, error) {
	c := container{
		Label: d.Label(), Node: d.String("node"), VMID: d.Int("vmid"),
		Hostname: d.OptionalString("hostname", d.Label()), Template: d.String("template"),
		Cores: d.Int("cores"), Memory: d.Int("memory"), PublicKeys: d.Strings("public_keys"),
		Unprivileged: d.Bool("unprivileged", true), Start: d.Bool("start", true), Nesting: d.Bool("nesting", false),
	}
	root := d.Object("rootfs")
	root.Only("storage", "size")
	c.Storage, c.Size = root.String("storage"), root.Int("size")
	net := d.Object("network")
	net.Only("bridge", "ip", "gateway")
	c.Bridge, c.IP, c.Gateway = net.String("bridge"), net.String("ip"), net.OptionalString("gateway", "")
	if err := d.Err(); err != nil {
		return c, err
	}
	if !nodePattern.MatchString(c.Node) || c.VMID < 100 || c.VMID > 999999999 {
		return c, errors.New("node must be a Proxmox node name and vmid an integer between 100 and 999999999")
	}
	if len(c.Hostname) < 1 || len(c.Hostname) > 253 {
		return c, errors.New("hostname must be a valid DNS hostname")
	}
	for _, part := range strings.Split(c.Hostname, ".") {
		if !nodePattern.MatchString(part) {
			return c, errors.New("hostname must contain valid DNS labels")
		}
	}
	if !templatePattern.MatchString(c.Template) {
		return c, errors.New("template must be a storage:vztmpl/FILENAME volume ID")
	}
	if !storagePattern.MatchString(c.Storage) || c.Size < 1 || c.Size > 1048576 {
		return c, errors.New("rootfs requires a storage ID and size in GiB between 1 and 1048576")
	}
	if c.Cores < 1 || c.Cores > 8192 || c.Memory < 16 || c.Memory > 1073741824 {
		return c, errors.New("cores must be between 1 and 8192; memory must be MiB between 16 and 1073741824")
	}
	if !bridgePattern.MatchString(c.Bridge) {
		return c, errors.New("network.bridge must be a valid Linux interface name")
	}
	if c.IP == "dhcp" {
		if c.Gateway != "" {
			return c, errors.New("network.gateway must be omitted with DHCP")
		}
	} else {
		prefix, err := netip.ParsePrefix(c.IP)
		if err != nil || !usableIPv4(prefix.Addr()) {
			return c, errors.New("network.ip must be dhcp or a usable IPv4 address with CIDR prefix")
		}
		if c.Gateway != "" {
			gateway, err := netip.ParseAddr(c.Gateway)
			if err != nil || !usableIPv4(gateway) {
				return c, errors.New("network.gateway must be a usable IPv4 address")
			}
		}
	}
	keys := []string{}
	for _, key := range c.PublicKeys {
		pub, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(key))
		if err != nil || len(options) != 0 || len(strings.TrimSpace(string(rest))) != 0 {
			return c, errors.New("public_keys must contain complete OpenSSH public keys without options")
		}
		keys = append(keys, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))))
	}
	if len(keys) == 0 {
		return c, errors.New("public_keys requires at least one SSH public key")
	}
	slices.Sort(keys)
	c.PublicKeys = slices.Compact(keys)
	c.KeysHash = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(c.PublicKeys, "\n"))))
	return c, nil
}

func usableIPv4(ip netip.Addr) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast() && !ip.IsLoopback()
}

func diffContainer(have, want container) []plugin.Change {
	changes := []plugin.Change{}
	add := func(attr string, from, to any) {
		a, b := fmt.Sprint(from), fmt.Sprint(to)
		if a != b {
			changes = append(changes, plugin.Change{Attribute: attr, From: a, To: b})
		}
	}
	add("hostname", have.Hostname, want.Hostname)
	add("template", have.Template, want.Template)
	add("cores", have.Cores, want.Cores)
	add("memory", have.Memory, want.Memory)
	add("rootfs", fmt.Sprintf("%s:%d", have.Storage, have.Size), fmt.Sprintf("%s:%d", want.Storage, want.Size))
	add("network", have.Bridge+" "+have.IP+" "+have.Gateway, want.Bridge+" "+want.IP+" "+want.Gateway)
	add("public_keys", have.KeysHash, want.KeysHash)
	add("unprivileged", have.Unprivileged, want.Unprivileged)
	add("nesting", have.Nesting, want.Nesting)
	if want.Start && !have.Running {
		add("start", false, true)
	}
	return changes
}
