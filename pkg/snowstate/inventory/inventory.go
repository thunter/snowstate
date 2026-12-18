// Package inventory extracts the Inventory of a state version: what it
// manages, and only the allowlisted identifying attributes, never anything
// the state marks sensitive (SPEC §6.2.1).
package inventory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/thunter/snowstate/pkg/snowstate/keys"
	"github.com/thunter/snowstate/pkg/snowstate/store"
)

// codeVersion changes whenever extraction changes what it captures. With the
// allowlist it makes up a Rules fingerprint, so snowstate inventory rebuild
// knows which versions are out of date.
const codeVersion = 5

// maxIdentityLength is the longest identifying value kept, so no large or
// structured value slips through.
const maxIdentityLength = 256

// Rules says what extraction keeps beyond structure.
type Rules struct {
	// IdentityAttributes is the allowlist of identifying attributes. Anything
	// the state marks sensitive is skipped whatever the list says.
	IdentityAttributes []string
}

// DefaultRules is the default allowlist. id is left out, because it is
// sometimes a credential, such as an AWS access key ID.
func DefaultRules() Rules {
	return Rules{IdentityAttributes: []string{"name", "fully_qualified_name", "arn", "self_link"}}
}

// Fingerprint identifies the rules: the code version and the sorted
// allowlist, as JSON so no two lists can share one. A change to either makes
// earlier Inventory out of date.
func (r Rules) Fingerprint() string {
	names := slices.Compact(slices.Sorted(slices.Values(r.IdentityAttributes)))
	if names == nil {
		names = []string{}
	}
	list, _ := json.Marshal(names) // a []string always marshals
	return fmt.Sprintf("%d:%s", codeVersion, list)
}

// state holds only the fields extraction reads. Attribute values stay raw
// bytes, and only allowlisted ones are ever decoded.
type state struct {
	Version           *int              `json:"version"`
	EncryptionVersion string            `json:"encryption_version"`
	Resources         []resource        `json:"resources"`
	Outputs           map[string]output `json:"outputs"`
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
	// Attributes are kept raw, and only allowlisted keys are ever decoded.
	Attributes          map[string]json.RawMessage `json:"attributes"`
	SensitiveAttributes json.RawMessage            `json:"sensitive_attributes"`
	IndexKey            json.RawMessage            `json:"index_key"`
	Status              string                     `json:"status"`
	Deposed             string                     `json:"deposed"`
	Dependencies        []string                   `json:"dependencies"`
}

// Extract returns the Inventory of a state. It never fails: a state it can't
// read gives a skipped Inventory with a reason, so the write still succeeds.
func Extract(body []byte, rules Rules) store.Inventory {
	fingerprint := rules.Fingerprint()
	inv := store.Inventory{Status: store.InventoryExtracted, Rules: fingerprint}
	skip := func(reason string) store.Inventory {
		return store.Inventory{Status: store.InventorySkipped, Reason: reason, Rules: fingerprint}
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
			in.Identifying = identifying(i, rules.IdentityAttributes)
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
			if r.Mode == "data" && r.Type == "terraform_remote_state" {
				inv.StateLinks = append(inv.StateLinks, stateLink(in, i))
			}
		}
	}
	inv.Outputs = outputsOf(s.Outputs)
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

// identity keeps the allowlisted attributes that are short strings and that
// the state doesn't mark sensitive. If the sensitive markings can't be read,
// it keeps nothing, because it can't tell what is safe.
func identifying(i instance, allowlist []string) map[string]string {
	if len(allowlist) == 0 || len(i.Attributes) == 0 {
		return nil
	}
	sensitive, ok := sensitiveNames(i.SensitiveAttributes)
	if !ok {
		return nil
	}
	var out map[string]string
	for _, name := range allowlist {
		raw, present := i.Attributes[name]
		if !present || sensitive[name] {
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil || value == "" || utf8.RuneCountInString(value) > maxIdentityLength {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[name] = value
	}
	return out
}

// step is one step of a path to an attribute, as state records it.
type step struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// sensitiveNames lists the top-level attributes that any sensitive path
// starts at. State has recorded a path both as a list of steps and as a lone
// step, so both are read. Anything else can't be read safely.
func sensitiveNames(raw json.RawMessage) (map[string]bool, bool) {
	names := map[string]bool{}
	if len(raw) == 0 || string(raw) == "null" {
		return names, true
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil, false
	}
	for _, e := range entries {
		var path []step
		if json.Unmarshal(e, &path) != nil {
			var lone step
			if json.Unmarshal(e, &lone) != nil {
				return nil, false
			}
			path = []step{lone}
		}
		// An empty path is the whole object, so nothing in it is safe.
		if len(path) == 0 {
			return nil, false
		}
		name, isName := path[0].Value.(string)
		if path[0].Type != "get_attr" || !isName {
			return nil, false
		}
		names[name] = true
	}
	return names, true
}

// output holds what extraction reads of an output. Its value is never
// decoded.
type output struct {
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
}

// outputsOf lists outputs by name, with their type and sensitive flag.
func outputsOf(outputs map[string]output) []store.Output {
	var out []store.Output
	for _, name := range slices.Sorted(maps.Keys(outputs)) {
		o := outputs[name]
		var typ bytes.Buffer
		if json.Compact(&typ, o.Type) != nil {
			typ.Reset()
		}
		out = append(out, store.Output{Name: name, Type: typ.String(), Sensitive: o.Sensitive})
	}
	return out
}

// stateLink records which backend a terraform_remote_state data source reads,
// and, for a snowstate address, which state. The configuration can hold a
// backend password, which state doesn't mark sensitive, so only its address
// is decoded, and only the state key is kept.
func stateLink(in store.Instance, i instance) store.StateLink {
	link := store.StateLink{From: in.Address, FromResource: in.Resource}
	// As for identifying attributes, markings that can't be read keep nothing.
	sensitive, ok := sensitiveNames(i.SensitiveAttributes)
	if !ok || sensitive["backend"] {
		return link
	}
	var backend string
	if json.Unmarshal(i.Attributes["backend"], &backend) != nil {
		return link
	}
	link.Backend = backend
	if backend != "http" || sensitive["config"] {
		return link
	}
	var config struct {
		Value struct {
			Address string `json:"address"`
		} `json:"value"`
	}
	if json.Unmarshal(i.Attributes["config"], &config) == nil {
		link.TargetKey = stateKeyFromAddress(config.Value.Address)
	}
	return link
}

// stateKeyFromAddress returns the state key in a snowstate http backend
// address, which ends /v1/states/<key>, or "" for any other address.
func stateKeyFromAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	_, key, found := strings.Cut(u.EscapedPath(), "/v1/states/")
	key = strings.TrimSuffix(key, "/")
	if !found || keys.Validate(key) != nil {
		return ""
	}
	return key
}
