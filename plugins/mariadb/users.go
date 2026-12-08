package mariadb

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/zclconf/go-cty/cty"
)

var catalogAttribute = plugin.Attribute{Name: "users", Members: []plugin.Attribute{
	{Name: "name", Required: true}, {Name: "password", Required: true, Sensitive: true}, {Name: "host"},
	{Name: "grants", Members: []plugin.Attribute{
		{Name: "database", Required: true}, {Name: "privileges", Required: true}, {Name: "grant_option"},
	}},
}}

var grantAttributes = []plugin.Attribute{
	{Name: "database", Required: true}, {Name: "user", Required: true}, {Name: "host"},
	{Name: "privileges", Required: true}, {Name: "grant_option"},
}

type accountProvision struct {
	account operation
	grants  []operation
}

func decodeCatalog(d *plugin.Decoder) ([]accountProvision, error) {
	accounts := []accountProvision{}
	seen := map[string]bool{}
	count := 0
	for _, user := range d.Objects("users") {
		o := operation{
			user: user.String("name"), host: user.OptionalString("host", "localhost"),
			password: user.Secret("password"),
		}
		if err := user.Err(); err != nil {
			return nil, err
		}
		if err := validateAccount(o); err != nil {
			return nil, err
		}
		if err := validatePassword(o.password); err != nil {
			return nil, err
		}
		// MariaDB compares account host names without case sensitivity.
		key := o.user + "\x00" + strings.ToLower(o.host)
		if seen[key] {
			return nil, errors.New("duplicate MariaDB user/host in users")
		}
		seen[key] = true
		account := accountProvision{account: o, grants: []operation{}}
		for _, grant := range user.Objects("grants") {
			// Use the original grant decoder so both syntaxes share the SQL
			// allowlist, literal database scope and default delegation policy.
			values := map[string]cty.Value{
				"database": cty.StringVal(grant.String("database")),
				"user":     cty.StringVal(o.user), "host": cty.StringVal(o.host),
				"grant_option": cty.BoolVal(grant.Bool("grant_option", false)),
			}
			list := []cty.Value{}
			for _, privilege := range grant.Strings("privileges") {
				list = append(list, cty.StringVal(privilege))
			}
			values["privileges"] = cty.TupleVal(list)
			if err := grant.Err(); err != nil {
				return nil, err
			}
			decoded, err := decodeGrant(plugin.NewDecoder("grant", values, grantAttributes, nil))
			if err != nil {
				return nil, err
			}
			account.grants = append(account.grants, decoded)
		}
		accounts = append(accounts, account)
		count += 1 + len(account.grants)
		if count > 10_000 {
			return nil, errors.New("MariaDB users exceed 10000 provisioning operations")
		}
	}
	return accounts, d.Err()
}

func decodeSelectedUsers(d *plugin.Decoder) ([]accountProvision, error) {
	accounts, err := decodeCatalog(d)
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, errors.New("declare at least one MariaDB user before creating users")
	}
	if !d.Has("user") {
		if d.Has("host") {
			return nil, errors.New("MariaDB host selector requires a user")
		}
		return accounts, nil
	}
	name := d.String("user")
	host := d.OptionalString("host", "")
	if err := d.Err(); err != nil {
		return nil, err
	}
	selected := []accountProvision{}
	for _, account := range accounts {
		if account.account.user == name && (!d.Has("host") || strings.EqualFold(account.account.host, host)) {
			selected = append(selected, account)
		}
	}
	if len(selected) != 1 {
		return nil, errors.New("MariaDB user selection must match one declared account; supply a host for ambiguous names")
	}
	return selected, nil
}

func applyUsers(ctx context.Context, r plugin.Run[settings], accounts []accountProvision) error {
	for _, account := range accounts {
		if err := applyUser(ctx, r, account.account); err != nil {
			return fmt.Errorf("create MariaDB user: %w", err)
		}
		for _, grant := range account.grants {
			if err := applyGrant(ctx, r, grant); err != nil {
				return fmt.Errorf("grant MariaDB access: %w", err)
			}
		}
	}
	return nil
}
