// Package inventory extracts the Inventory of a state version: what it
// manages, without any attribute values (SPEC §6.2.1).
package inventory

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/thunter/snowstate/pkg/snowstate/store"
)

// RulesVersion changes whenever extraction changes what it captures, so
// snowstate inventory rebuild knows which versions are out of date.
const RulesVersion = 2

// state holds only the fields extraction reads. Attributes are never
// decoded, so their values can't end up in the Inventory.
type state struct {
	Version           *int       `json:"version"`
	EncryptionVersion string     `json:"encryption_version"`
	Resources         []resource `json:"resources"`
}

type resource struct {
	Module    string     `json:"module"`
	Mode      string     `json:"mode"`
	Type      string     `json:"type"`
	Name      string     `json:"name"`
	Provider  string     `json:"provider"`
	Instances []instance `json:"instances"`
}

type instance struct {
	IndexKey     json.RawMessage `json:"index_key"`
	Status       string          `json:"status"`
	Deposed      string          `json:"deposed"`
	Dependencies []string        `json:"dependencies"`
}

// Extract returns the Inventory of a state. It never fails: a state it can't
// read gives a skipped Inventory with a reason, so the write still succeeds.
func Extract(body []byte) store.Inventory {
	inv := store.Inventory{Status: store.InventoryExtracted, RulesVersion: RulesVersion}
	skip := func(reason string) store.Inventory {
		return store.Inventory{Status: store.InventorySkipped, Reason: reason, RulesVersion: RulesVersion}
	}
	var s state
	if err := json.Unmarshal(body, &s); err != nil {
		// A fixed reason: the decoder's message can quote the state itself.
		return skip("not valid JSON for a state")
	}
	switch {
	case s.EncryptionVersion != "":
		return skip("the state is encrypted")
	case s.Version == nil:
		return skip("the state has no format version")
	case *s.Version != 4:
		return skip(fmt.Sprintf("state format version %d is not supported", *s.Version))
	}
	seen := map[string]bool{}
	var pending []store.Dependency
	targets := map[string][]target{} // by configuration address
	for _, r := range s.Resources {
		for _, m := range modulesOf(r.Module) {
			if !seen[m.Path] {
				seen[m.Path] = true
				inv.Modules = append(inv.Modules, m)
			}
		}
		for _, i := range r.Instances {
			in := newInstance(r, i)
			inv.Instances = append(inv.Instances, in)
			if !hasTarget(targets[in.ConfigAddress], in.Resource) {
				targets[in.ConfigAddress] = append(targets[in.ConfigAddress], target{in.Resource, r.Module})
			}
			// A deposed object is on its way out, so its links are left out.
			if i.Deposed != "" {
				continue
			}
			for _, to := range i.Dependencies {
				pending = append(pending, store.Dependency{From: in.Address, FromResource: in.Resource, To: to})
			}
		}
	}
	modules := map[string]string{} // from Resource to its module path
	for _, in := range inv.Instances {
		modules[in.Resource] = in.Module
	}
	for _, d := range pending {
		inv.Dependencies = append(inv.Dependencies, resolve(d, modules[d.FromResource], targets[d.To])...)
	}
	return inv
}

// target is a Resource a Dependency can resolve to.
type target struct{ resource, module string }

func hasTarget(ts []target, resource string) bool {
	for _, t := range ts {
		if t.resource == resource {
			return true
		}
	}
	return false
}

// resolve turns a Dependency on a configuration address into one entry per
// Resource it means. Inside a repeated module, Terraform records a
// Dependency without the module's key, so only the source's own copy counts;
// from outside, every copy does. With no match, the target is gone.
func resolve(d store.Dependency, from string, candidates []target) []store.Dependency {
	var out []store.Dependency
	for _, c := range candidates {
		if sameCopy(from, c.module) {
			r := d
			r.ToResource = c.resource
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return []store.Dependency{d}
	}
	return out
}

// sameCopy reports whether two module paths agree on every module instance
// they share, that is, until their configuration paths part.
func sameCopy(a, b string) bool {
	x, y := moduleSegments(a), moduleSegments(b)
	for i := 0; i < min(len(x), len(y)); i++ {
		if configPath(x[i]) != configPath(y[i]) {
			return true
		}
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func newInstance(r resource, i instance) store.Instance {
	key := strings.TrimSpace(string(i.IndexKey))
	if key == "null" {
		key = ""
	}
	local := r.Type + "." + r.Name
	if r.Mode == "data" {
		local = "data." + local
	}
	resource, config := local, local
	if r.Module != "" {
		resource = r.Module + "." + local
		config = configPath(r.Module) + "." + local
	}
	address := resource
	if key != "" {
		address += "[" + key + "]"
	}
	status := i.Status
	if i.Deposed != "" {
		status = "deposed"
	}
	return store.Instance{
		Address: address, Resource: resource, ConfigAddress: config, Mode: r.Mode, Type: r.Type, Name: r.Name, Module: r.Module,
		Provider: r.Provider, IndexKey: key, Status: status, Deposed: i.Deposed,
	}
}

// modulesOf lists the module instances a module path passes through, from
// the outermost. It splits only between modules, never inside a key such as
// module.zone["a.b"].
func modulesOf(path string) []store.Module {
	var out []store.Module
	parent := ""
	for _, seg := range moduleSegments(path) {
		full := seg
		if parent != "" {
			full = parent + "." + seg
		}
		out = append(out, store.Module{Path: full, Parent: parent, Name: strings.TrimPrefix(seg, "module.")})
		parent = full
	}
	return out
}

// configPath removes every module key from a module path, which is how
// Terraform writes a Dependency's target.
func configPath(path string) string {
	segs := moduleSegments(path)
	for i, seg := range segs {
		if b := strings.IndexByte(seg, '['); b >= 0 {
			segs[i] = seg[:b]
		}
	}
	return strings.Join(segs, ".")
}

// moduleSegments splits a module path into its "module.<name>[key]" parts. A
// dot inside a quoted key, or an escaped quote, does not end a part.
func moduleSegments(path string) []string {
	var out []string
	start, depth, quoted, escaped := 0, 0, false, false
	for i := 0; i < len(path); i++ {
		c := path[i]
		switch {
		case escaped:
			escaped = false
		case quoted && c == '\\':
			escaped = true
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[':
			depth++
		case c == ']':
			depth--
		case c == '.' && depth == 0 && strings.HasPrefix(path[i+1:], "module.") && i > start+len("module"):
			out = append(out, path[start:i])
			start = i + 1
		}
	}
	if path != "" {
		out = append(out, path[start:])
	}
	return out
}
