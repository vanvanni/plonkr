// Package plugins is the composition list of first-party integrations.
package plugins

import (
	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/plugins/mariadb"
	"github.com/vanvanni/plonkr/plugins/proxmox"
)

// All returns the compiled-in first-party providers.
func All() plugin.Set {
	s, err := plugin.NewSet(proxmox.Plugin(), mariadb.Plugin())
	if err != nil {
		panic(err)
	}
	return s
}
