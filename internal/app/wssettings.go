package app

import "github.com/rohanthewiz/cats/internal/workspace"

// settingsPatch turns a workspace.settings params object into the patch
// Session.UpdateWorkspaceSettings applies, validating every field it names
// first.
//
// All of the validation happens here, before the patch exists, so a params
// object with one bad field changes nothing — there is no half-applied state
// in which the branch moved but the env was refused. Each Normalize* call is
// the one rule for its field; the dialog and catctl send raw text and get the
// same refusal in the same words.
//
// The returned closure only assigns: a field the params did not name (nil
// pointer) is left exactly as it was, which is the patch contract that lets two
// clients set different settings without undoing each other.
//
//	params field  ─ nil ──────────────► untouched
//	              ─ "" / {} ──────────► back to the default
//	              ─ value ─ Normalize ─► stored (or the whole call fails)
func settingsPatch(p WorkspaceSettingsParams) (func(*workspace.Settings), error) {
	var sets []func(*workspace.Settings)

	// The four string settings share one shape: normalize if named, then queue
	// the assignment. The queued closure captures the NORMALIZED value, not the
	// params, so what is applied is exactly what was checked.
	for _, f := range []struct {
		v      *string
		norm   func(string) (string, error)
		assign func(*workspace.Settings, string)
	}{
		{p.DevBranch, workspace.NormalizeDevBranch, func(s *workspace.Settings, v string) { s.DevBranch = v }},
		{p.SyncRemote, workspace.NormalizeSyncRemote, func(s *workspace.Settings, v string) { s.SyncRemote = v }},
		{p.IdleAgents, workspace.NormalizeIdleAgents, func(s *workspace.Settings, v string) { s.IdleAgents = v }},
		{p.StartDir, workspace.NormalizeStartDir, func(s *workspace.Settings, v string) { s.StartDir = v }},
	} {
		if f.v == nil {
			continue
		}
		clean, err := f.norm(*f.v)
		if err != nil {
			return nil, err
		}
		sets = append(sets, func(s *workspace.Settings) { f.assign(s, clean) })
	}

	// Env replaces the whole set (see WorkspaceSettingsParams.Env).
	if p.Env != nil {
		env, err := workspace.NormalizeEnv(*p.Env)
		if err != nil {
			return nil, err
		}
		sets = append(sets, func(s *workspace.Settings) { s.Env = env })
	}

	return func(s *workspace.Settings) {
		for _, apply := range sets {
			apply(s)
		}
	}, nil
}
