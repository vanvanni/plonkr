package proxmox

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/secret"
	"golang.org/x/crypto/ssh"
)

var (
	nodePattern     = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	storagePattern  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
	bridgePattern   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$`)
	netNamePattern  = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)
	tokenIDPattern  = regexp.MustCompile(`^[a-zA-Z0-9_.-]+@[a-zA-Z0-9_.-]+![a-zA-Z0-9_.-]+$`)
	templatePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*:vztmpl/[a-zA-Z0-9][a-zA-Z0-9_.+-]*$`)
)

type container struct {
	Label, Node, Hostname, Template string
	VMID, Cores, Memory             int
	Storage                         string
	Size                            int
	NetName, Bridge, IP, Gateway    string
	VLANTag                         *int
	PublicKeys                      []string
	KeysHash                        string
	RootPassword                    secret.Value
	Unprivileged, Start, Nesting    bool
	StartOnBoot                     *bool
	// Observed values used for guarded updates, not user-facing settings.
	Digest, NetConfig, Features, Description string
	Running, OnBoot                          bool
}

// Plugin registers lxc_create as a managed object, retaining repeat-run and approval semantics.
func Plugin() plugin.Plugin {
	return plugin.New(plugin.Spec[*client]{
		Name: "proxmox", Summary: "Create and configure Proxmox VE LXC containers.",
		Settings: []plugin.Attribute{
			{Name: "endpoint", Required: true}, {Name: "token_id", Required: true},
			{Name: "token_secret", Required: true, Sensitive: true},
			{Name: "tls_fingerprint"}, {Name: "insecure"}, {Name: "timeout"},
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
				{Name: "root_password", Sensitive: true},
				{Name: "start"}, {Name: "start_on_boot"}, {Name: "nesting"},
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
	net.Only("name", "bridge", "ip", "gateway", "tag")
	c.NetName = net.OptionalString("name", "eth0")
	c.Bridge, c.IP, c.Gateway = net.String("bridge"), net.String("ip"), net.OptionalString("gateway", "")
	if net.Has("tag") {
		tag := net.Int("tag")
		c.VLANTag = &tag
	}
	if d.Has("start_on_boot") {
		onBoot := d.Bool("start_on_boot", false)
		c.StartOnBoot = &onBoot
	}
	if d.Has("root_password") {
		c.RootPassword = d.Secret("root_password")
	}
	if err := d.Err(); err != nil {
		return c, err
	}
	if d.Has("root_password") {
		password := c.RootPassword.Reveal()
		if utf8.RuneCountInString(password) < 5 || strings.ContainsAny(password, "\x00\r\n") {
			return c, errors.New("root_password must be at least five characters and contain no NUL or line breaks")
		}
	}
	if !nodePattern.MatchString(c.Node) {
		return c, errors.New("node must be a valid Proxmox node name")
	}
	if c.VMID < 100 || c.VMID > 999999999 {
		return c, errors.New("vmid must be between 100 and 999999999")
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
	if !storagePattern.MatchString(c.Storage) {
		return c, errors.New("rootfs.storage must be a valid Proxmox storage ID")
	}
	if c.Size < 1 || c.Size > 1048576 {
		return c, errors.New("rootfs.size must be between 1 and 1048576 GiB")
	}
	if c.Cores < 1 || c.Cores > 8192 {
		return c, errors.New("cores must be between 1 and 8192")
	}
	if c.Memory < 16 || c.Memory > 1073741824 {
		return c, errors.New("memory must be between 16 and 1073741824 MiB")
	}
	if !bridgePattern.MatchString(c.Bridge) {
		return c, errors.New("network.bridge must be a valid Linux interface name")
	}
	if !validNetName(c.NetName) {
		return c, errors.New("network.name must be a valid Linux interface name other than lo")
	}
	if c.VLANTag != nil && (*c.VLANTag < 0 || *c.VLANTag > 4094) {
		return c, errors.New("network.tag must be 1–4094, or 0 to remove the tag")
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
	for i, key := range c.PublicKeys {
		pub, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(key))
		if err != nil || len(options) != 0 || len(strings.TrimSpace(string(rest))) != 0 {
			return c, fmt.Errorf("public_keys[%d] must be one complete OpenSSH public key without authorized_keys options", i)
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

func validNetName(name string) bool {
	return netNamePattern.MatchString(name) && name != "." && name != ".." && name != "lo"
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
	add("network", have.NetConfig, networkConfig(want, have.NetConfig))
	add("public_keys", have.KeysHash, want.KeysHash)
	add("unprivileged", have.Unprivileged, want.Unprivileged)
	add("nesting", have.Nesting, want.Nesting)
	if want.StartOnBoot != nil {
		add("start_on_boot", have.OnBoot, *want.StartOnBoot)
	}
	if want.Start && !have.Running {
		add("start", false, true)
	}
	return changes
}
