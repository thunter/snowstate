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
const RulesVersion = 1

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
	IndexKey json.RawMessage `json:"index_key"`
	Status   string          `json:"status"`
	Deposed  string          `json:"deposed"`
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
	for _, r := range s.Resources {
		for _, i := range r.Instances {
			inv.Instances = append(inv.Instances, newInstance(r, i))
		}
	}
	return inv
}

func newInstance(r resource, i instance) store.Instance {
	key := strings.TrimSpace(string(i.IndexKey))
	if key == "null" {
		key = ""
	}
	address := r.Type + "." + r.Name
	if r.Mode == "data" {
		address = "data." + address
	}
	if r.Module != "" {
		address = r.Module + "." + address
	}
	if key != "" {
		address += "[" + key + "]"
	}
	status := i.Status
	if i.Deposed != "" {
		status = "deposed"
	}
	return store.Instance{
		Address: address, Mode: r.Mode, Type: r.Type, Name: r.Name, Module: r.Module,
		Provider: r.Provider, IndexKey: key, Status: status, Deposed: i.Deposed,
	}
}
