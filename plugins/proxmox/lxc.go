package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/vanvanni/plonkr/plugin"
)

const marker = "plonkr-lxc-v1:"

// Proxmox does not retain the source archive or injected keys in its config.
// Keep their creation inputs on the object, without a controller state file.
type identity struct{ Label, Template, KeysHash string }

func description(c container) string {
	b, _ := json.Marshal(identity{Label: c.Label, Template: c.Template, KeysHash: c.KeysHash})
	return "Managed by Plonkr\n" + marker + string(b)
}

func (c container) path() string { return fmt.Sprintf("/nodes/%s/lxc/%d", c.Node, c.VMID) }

func readContainer(ctx context.Context, r plugin.Run[*client], want container) (container, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.Client.timeout)
	defer cancel()
	var resources []struct {
		VMID int    `json:"vmid"`
		Node string `json:"node"`
		Type string `json:"type"`
	}
	if err := r.Client.request(ctx, "GET", "/cluster/resources?type=vm", nil, &resources); err != nil {
		return container{}, false, err
	}
	found := false
	for _, resource := range resources {
		if resource.VMID != want.VMID {
			continue
		}
		if resource.Type != "lxc" || resource.Node != want.Node {
			return container{}, false, fmt.Errorf("VMID %d belongs to %s on node %s; refusing to modify it", want.VMID, resource.Type, resource.Node)
		}
		found = true
	}
	if !found {
		return container{}, false, nil
	}
	var cfg struct {
		Hostname     string `json:"hostname"`
		Description  string `json:"description"`
		Cores        int    `json:"cores"`
		Memory       int    `json:"memory"`
		RootFS       string `json:"rootfs"`
		Net0         string `json:"net0"`
		Unprivileged int    `json:"unprivileged"`
		OnBoot       int    `json:"onboot"`
		Features     string `json:"features"`
		Digest       string `json:"digest"`
		Lock         string `json:"lock"`
		Template     int    `json:"template"`
	}
	if err := r.Client.request(ctx, "GET", want.path()+"/config?current=1", nil, &cfg); err != nil {
		return container{}, false, err
	}
	var meta identity
	_, encoded, ok := strings.Cut(cfg.Description, marker)
	if !ok || json.Unmarshal([]byte(strings.TrimSpace(encoded)), &meta) != nil || meta.Label != want.Label {
		return container{}, false, fmt.Errorf("VMID %d is not the Plonkr container %q; refusing to adopt or overwrite it", want.VMID, want.Label)
	}
	if meta.Template == "" || len(meta.KeysHash) != 64 || cfg.Digest == "" || cfg.Template != 0 {
		return container{}, false, errors.New("container identity/configuration is incomplete or is an LXC template")
	}
	if cfg.Lock != "" {
		return container{}, false, fmt.Errorf("container is locked (%s); wait for its Proxmox task to finish", cfg.Lock)
	}
	net := parseOptions(cfg.Net0)
	if !validNetName(net["name"]) {
		return container{}, false, errors.New("managed net0 has no valid interface name")
	}
	root := parseOptions(cfg.RootFS)
	storage, _, ok := strings.Cut(root["volume"], ":")
	if !ok {
		return container{}, false, errors.New("cannot read container rootfs storage")
	}
	size, err := sizeGiB(root["size"])
	if err != nil {
		return container{}, false, err
	}
	var status struct {
		Status string `json:"status"`
	}
	if err := r.Client.request(ctx, "GET", want.path()+"/status/current", nil, &status); err != nil {
		return container{}, false, err
	}
	if status.Status != "running" && status.Status != "stopped" {
		return container{}, false, errors.New("unknown container runtime status")
	}
	return container{
		Label: want.Label, Node: want.Node, VMID: want.VMID, Hostname: cfg.Hostname,
		Template: meta.Template, KeysHash: meta.KeysHash, Cores: cfg.Cores, Memory: cfg.Memory,
		Storage: storage, Size: size, Unprivileged: cfg.Unprivileged == 1,
		Nesting: parseOptions(cfg.Features)["nesting"] == "1", OnBoot: cfg.OnBoot == 1,
		Digest: cfg.Digest, NetConfig: formatOptions(net), Features: cfg.Features,
		Description: cfg.Description, Running: status.Status == "running",
	}, true, nil
}

func createContainer(ctx context.Context, r plugin.Run[*client], want container) error {
	ctx, cancel := context.WithTimeout(ctx, r.Client.timeout)
	defer cancel()
	// Repeat the identity read immediately before mutation; never use force/restore.
	if _, found, err := readContainer(ctx, r, want); err != nil {
		return err
	} else if found {
		return errors.New("container appeared after planning; rerun to inspect it")
	}
	form := url.Values{
		"vmid": {strconv.Itoa(want.VMID)}, "hostname": {want.Hostname}, "ostemplate": {want.Template},
		"cores": {strconv.Itoa(want.Cores)}, "memory": {strconv.Itoa(want.Memory)},
		"rootfs": {fmt.Sprintf("%s:%d", want.Storage, want.Size)},
		"net0":   {networkConfig(want, "")}, "unprivileged": {bit(want.Unprivileged)},
		"ssh-public-keys": {strings.Join(want.PublicKeys, "\n")}, "description": {description(want)},
	}
	if want.Nesting {
		form.Set("features", "nesting=1")
	}
	if want.StartOnBoot != nil {
		form.Set("onboot", bit(*want.StartOnBoot))
	}
	if password := want.RootPassword.Reveal(); password != "" {
		form.Set("password", password)
	}
	if err := r.Client.task(ctx, "POST", "/nodes/"+want.Node+"/lxc", form, r.Out); err != nil {
		return err
	}
	if want.Start {
		return r.Client.task(ctx, "POST", want.path()+"/status/start", url.Values{}, r.Out)
	}
	return nil
}

func unchanged(ctx context.Context, r plugin.Run[*client], have container) (container, error) {
	current, found, err := readContainer(ctx, r, have)
	if err != nil {
		return container{}, err
	}
	if !found || current.Digest != have.Digest || current.Running != have.Running {
		return container{}, errors.New("container changed after planning; rerun to inspect it")
	}
	return current, nil
}

func updateContainer(ctx context.Context, r plugin.Run[*client], have, want container) error {
	ctx, cancel := context.WithTimeout(ctx, r.Client.timeout)
	defer cancel()
	if _, err := unchanged(ctx, r, have); err != nil {
		return err
	}
	form := url.Values{"digest": {have.Digest}}
	if have.Hostname != want.Hostname {
		form.Set("hostname", want.Hostname)
	}
	if have.Cores != want.Cores {
		form.Set("cores", strconv.Itoa(want.Cores))
	}
	if have.Memory != want.Memory {
		form.Set("memory", strconv.Itoa(want.Memory))
	}
	if net := networkConfig(want, have.NetConfig); net != have.NetConfig {
		form.Set("net0", net)
	}
	if want.StartOnBoot != nil && have.OnBoot != *want.StartOnBoot {
		form.Set("onboot", bit(*want.StartOnBoot))
	}
	if have.Nesting != want.Nesting {
		features := parseOptions(have.Features)
		features["nesting"] = bit(want.Nesting)
		form.Set("features", formatOptions(features))
	}
	if len(form) > 1 {
		if err := r.Client.request(ctx, "PUT", want.path()+"/config", form, nil); err != nil {
			return err
		}
	}
	if want.Start && !have.Running {
		if err := r.Client.task(ctx, "POST", want.path()+"/status/start", url.Values{}, r.Out); err != nil {
			return err
		}
	}
	current, found, err := readContainer(ctx, r, want)
	if err != nil {
		return err
	}
	if !found || len(diffContainer(current, want)) != 0 {
		return errors.New("container settings are not active yet; inspect pending changes in Proxmox (a restart may be required), then rerun")
	}
	return nil
}

func deleteContainer(ctx context.Context, r plugin.Run[*client], have container) error {
	ctx, cancel := context.WithTimeout(ctx, r.Client.timeout)
	defer cancel()
	if _, err := unchanged(ctx, r, have); err != nil {
		return err
	}
	if have.Running {
		if err := r.Client.task(ctx, "POST", have.path()+"/status/shutdown", url.Values{"timeout": {"60"}}, r.Out); err != nil {
			return err
		}
	}
	return r.Client.task(ctx, "DELETE", have.path(), nil, r.Out)
}

func resolveSSH(ctx context.Context, c *client, want container) (plugin.SSHConfig, error) {
	have, found, err := readContainer(ctx, plugin.Run[*client]{Client: c}, want)
	if err != nil {
		return plugin.SSHConfig{}, err
	}
	if !found || !have.Running {
		return plugin.SSHConfig{}, errors.New("container is absent or stopped; run proxmox creation first")
	}
	if networkConfig(want, have.NetConfig) != have.NetConfig {
		return plugin.SSHConfig{}, errors.New("container network differs from its definition; reconcile it before connecting")
	}
	if want.IP != "dhcp" {
		prefix, err := netip.ParsePrefix(want.IP)
		if err != nil {
			return plugin.SSHConfig{}, err
		}
		return plugin.SSHConfig{Host: prefix.Addr().String(), User: "root"}, nil
	}
	var interfaces []struct {
		Name      string `json:"name"`
		Inet      string `json:"inet"`
		Addresses []struct {
			Address string `json:"ip-address"`
		} `json:"ip-addresses"`
	}
	if err := c.request(ctx, "GET", want.path()+"/interfaces", nil, &interfaces); err != nil {
		return plugin.SSHConfig{}, err
	}
	addresses := []string{}
	for _, iface := range interfaces {
		if iface.Name != want.NetName {
			continue
		}
		candidates := []string{iface.Inet}
		for _, address := range iface.Addresses {
			candidates = append(candidates, address.Address)
		}
		for _, candidate := range candidates {
			candidate, _, _ = strings.Cut(candidate, "/")
			ip, err := netip.ParseAddr(candidate)
			if err == nil && usableIPv4(ip) {
				addresses = append(addresses, ip.String())
			}
		}
	}
	slices.Sort(addresses)
	addresses = slices.Compact(addresses)
	if len(addresses) == 0 {
		return plugin.SSHConfig{}, fmt.Errorf("waiting for a DHCP IPv4 address on %s", want.NetName)
	}
	if len(addresses) > 1 {
		return plugin.SSHConfig{}, fmt.Errorf("%s has multiple IPv4 addresses; use an explicit ssh_connect host", want.NetName)
	}
	return plugin.SSHConfig{Host: addresses[0], User: "root"}, nil
}

func networkConfig(want container, previous string) string {
	options := parseOptions(previous)
	options["name"], options["bridge"], options["ip"] = want.NetName, want.Bridge, want.IP
	delete(options, "gw")
	if want.Gateway != "" {
		options["gw"] = want.Gateway
	}
	if want.VLANTag != nil {
		if *want.VLANTag == 0 {
			delete(options, "tag")
		} else {
			options["tag"] = strconv.Itoa(*want.VLANTag)
		}
	}
	return formatOptions(options)
}

func parseOptions(s string) map[string]string {
	options := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		key, value, ok := strings.Cut(part, "=")
		if ok {
			options[key] = value
		} else if part != "" {
			options["volume"] = part
		}
	}
	return options
}

func formatOptions(options map[string]string) string {
	parts := []string{}
	for key, value := range options {
		parts = append(parts, key+"="+value)
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

func sizeGiB(s string) (int, error) {
	if len(s) < 2 {
		return 0, errors.New("rootfs has no readable size")
	}
	n, err := strconv.ParseFloat(s[:len(s)-1], 64)
	if err != nil {
		return 0, errors.New("invalid rootfs size")
	}
	switch s[len(s)-1] {
	case 'T':
		n *= 1024
	case 'G':
	case 'M':
		n /= 1024
	case 'K':
		n /= 1024 * 1024
	default:
		return 0, errors.New("unknown rootfs size unit")
	}
	if n < 1 || n > 1048576 || n != float64(int(n)) {
		return 0, errors.New("rootfs size must be a whole number of GiB")
	}
	return int(n), nil
}

func bit(value bool) string {
	if value {
		return "1"
	}
	return "0"
}
