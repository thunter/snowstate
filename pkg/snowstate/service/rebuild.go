package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/thunter/snowstate/pkg/snowstate/store"
)

// RebuildOptions chooses which versions RebuildInventory covers.
type RebuildOptions struct {
	Prefix      string // only state keys under this prefix
	AllVersions bool   // every version, not only current ones
}

// RebuildReport counts what RebuildInventory did.
type RebuildReport struct {
	Built    int // Inventory extracted and stored
	Skipped  int // stored as skipped, because the state can't be read, such as an encrypted one
	UpToDate int // already built with the current rules, so left alone
	Failed   int // couldn't be loaded or stored, and left as they were
}

// RebuildInventory builds the Inventory of versions written before it
// existed, or with other rules. It reads state bodies and replaces stored
// Inventory, so it is an admin action. A version whose Inventory was built
// with the current rules is left alone, which makes running it again cheap. A
// version that fails is counted and the rest carry on, except when Snowflake
// refuses, since every other version would be refused too (D92).
func (s *Service) RebuildInventory(ctx context.Context, p Principal, o RebuildOptions) (*RebuildReport, error) {
	if s.opts.InventoryDisabled {
		return nil, errors.New("inventory is switched off: set inventory.enabled to rebuild it")
	}
	if err := s.authorize(ctx, p, ActionAdmin, store.ActionInventoryRebuild, ""); err != nil {
		return nil, err
	}
	r := &RebuildReport{}
	err := s.rebuild(ctx, p, o, r)
	s.audit.add(s.event(ctx, p, store.ActionInventoryRebuild, "", "", "", err, map[string]any{
		"prefix": o.Prefix, "all_versions": o.AllVersions,
		"built": r.Built, "skipped": r.Skipped, "up_to_date": r.UpToDate, "failed": r.Failed}))
	return r, err
}

func (s *Service) rebuild(ctx context.Context, p Principal, o RebuildOptions, r *RebuildReport) error {
	states, err := s.st.ListStates(ctx, store.ListOptions{Prefix: o.Prefix})
	if err != nil {
		return err
	}
	want := s.rules().Fingerprint()
	var failures []error
	for i := range states {
		m := &states[i]
		if s.authz.Authorize(ctx, p, ActionAdmin, m.Key) != nil {
			continue
		}
		ids := []string{m.CurrentVersionID}
		if o.AllVersions {
			versions, err := s.st.ListVersions(ctx, m.Key, 0)
			if err != nil {
				return fmt.Errorf("rebuild %s: %w", m.Key, err)
			}
			ids = ids[:0]
			for _, v := range versions {
				if v.InventoryRules == want {
					r.UpToDate++ // known from the listing, without reading the version
					continue
				}
				ids = append(ids, v.ID)
			}
		}
		for _, id := range ids {
			status, err := s.rebuildVersion(ctx, m.Key, id, want)
			switch {
			case errors.Is(err, store.ErrForbidden):
				r.Failed++
				return fmt.Errorf("rebuild %s version %s: %w", m.Key, id, err)
			case err != nil:
				r.Failed++
				failures = append(failures, fmt.Errorf("%s version %s: %w", m.Key, id, err))
			case status == "":
				r.UpToDate++
			case status == store.InventorySkipped:
				r.Skipped++
			default:
				r.Built++
			}
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%d versions could not be rebuilt: %w", len(failures), errors.Join(failures...))
	}
	return nil
}

// rebuildVersion rebuilds one version's Inventory and returns its new
// status, or "" when it was already built with the rules want.
func (s *Service) rebuildVersion(ctx context.Context, key, id, want string) (string, error) {
	v, err := s.st.GetVersion(ctx, key, id)
	if err != nil {
		return "", err
	}
	if v.InventoryRules == want {
		return "", nil
	}
	blob, err := s.load(ctx, v)
	if err != nil {
		return "", err
	}
	v.Inventory = s.extract(blob.Body)
	if err := s.st.InTx(ctx, key, func(tx store.Tx) error { return tx.ReplaceInventory(ctx, v) }); err != nil {
		return "", err
	}
	return v.Inventory.Status, nil
}
