// Package theme is the catway UI's named color themes: the built-in palettes,
// the user's custom theme files, and themes shipped inside plugin directories.
//
// A theme is a flat map of CSS custom-property names (without the leading
// "--") to color values — the same vocabulary config.Theme.Colors always used.
// The package's job is to answer "what full palette should the served page
// carry?" for a theme name plus per-key user overrides, so the render side
// (catway's themeStyle) stays a dumb emitter.
//
// Authoring a theme does not require all ~30 keys: only the eight core colors
// are required, and Normalize fills every missing key from a small derivation
// table (e.g. panel defaults to bg, sel-fill to a translucent accent). The
// built-ins hand-author the keys where taste matters and lean on the same
// derivations for the rest, so built-in and user themes go through one path.
//
// House style (matching the rest of the repo): stdlib errors/fmt, no serr.
package theme

import (
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// DefaultName is the theme catway uses when the config names none (or names
// one that doesn't exist): the original GoNotes-style dark green.
const DefaultName = "cats-green"

// DefaultFont is the font stack used when neither the config nor the theme
// sets one (the value the page's stylesheet has always carried).
const DefaultFont = `ui-monospace, "SF Mono", Menlo, Consolas, monospace`

// Source values for Theme.Source. Plugin themes carry "plugin:<id>".
const (
	SourceBuiltin = "builtin"
	SourceUser    = "user"
)

// Theme is one named palette. Colors holds CSS custom-property values keyed by
// property name without the "--" prefix; a loaded theme may be sparse — callers
// render Normalize(t).Colors, never t.Colors directly.
type Theme struct {
	Name  string `yaml:"name" json:"name"`
	Label string `yaml:"label,omitempty" json:"label,omitempty"`
	// Dark drives UI grouping only (light/dark sections in the picker); it has
	// no rendering effect. File themes may omit it — see Normalize.
	Dark   bool              `yaml:"dark" json:"dark"`
	Colors map[string]string `yaml:"colors" json:"colors"`
	Font   string            `yaml:"font,omitempty" json:"font,omitempty"`
	// Source records where the theme came from (builtin / user / plugin:<id>).
	// Set by the loaders, never read from a file — a file can't claim a source.
	Source string `yaml:"-" json:"source,omitempty"`
}

// requiredKeys are the colors a theme must define — everything else derives.
var requiredKeys = []string{"bg", "fg", "muted", "line", "accent", "ok", "warn", "err"}

// derivations fills absent keys from present ones, in order (later rules may
// consume earlier results, e.g. chrome ← panel2 ← panel ← bg). alpha > 0 turns
// the source color translucent — that's how the selection washes and hover
// flashes track a theme's accent instead of staying hardcoded rgba() literals.
//
//	bg ─┬─ panel ── panel2 ── chrome        fg ─┬─ fg-strong ─┬─ fg-bright
//	    ├─ term-bg                              ├─ fg-soft    └─ chrome-fg
//	    └─ accent-fg                            ├─ chrome-fg-dim
//	 line ── chrome-focus                       ├─ term-fg
//	                                            └─ hover/scroll-thumb-idle (α)
//	muted ── ws-heading ─┬─ branch   (sparse themes only; built-ins author an orange)
//	                     ├─ blank    (idle agent, nothing asked yet)
//	                     └─ agent-3
//	 accent ─ heading · accent-dim(α) · done · prompts · sel-fill(α) · cm-cursor(α) · scroll-thumb(α)
//	 warn ─ todo · warn-fg · find-fill(α) · find-current(α)        err ─ err-fg · err-text
//	 ok ─ ok-fg                    done ─ done-fg
//	 agent-1..6 ← accent · done · ws-heading · heading · ok · todo (the palette's own hues)
var derivations = []struct {
	key   string
	from  string
	alpha float64 // 0 = copy verbatim; >0 = rgba(source, alpha)
}{
	{"panel", "bg", 0},
	{"panel2", "panel", 0},
	{"chrome", "panel2", 0},
	{"chrome-focus", "line", 0},
	{"term-bg", "bg", 0},
	{"term-fg", "fg", 0},
	{"heading", "accent", 0},
	// The group headers inside the sidebar's Workspaces and Usage lists: a
	// second tier of heading, so a theme that doesn't author one falls back to
	// plain muted label text — which is what those rows were before they were
	// themeable.
	{"ws-heading", "muted", 0},
	// The git branch in a pane header. Every built-in authors it as an orange of
	// its own (see builtin.go) so it stands out from the rest of the strip. This
	// fallback only reaches a sparse user theme that leaves it out. It still
	// follows ws-heading (and so muted) because a derivation can only copy a key
	// the theme already has, and no required key is reliably orange: warn is
	// the header's agent colour and err its dead-pane colour, and either would
	// make the branch look like one of those states.
	{"branch", "ws-heading", 0},
	// The idle-but-blank agent dot (an agent whose conversation has had nothing
	// asked of it). Meant to be a light brown; ws-heading is the one key every
	// built-in authors as a tan or olive brown, so a theme that leaves blank out
	// still gets a brown that belongs to its palette.
	{"blank", "ws-heading", 0},
	// The pane header's "prompts ▾" control. Meant to be the Cats green: the
	// default theme's accent, and every built-in authors a green of its own
	// tuned to its header strip. A sparse theme falls back to its accent —
	// its own brand colour, which is the role the green plays in the default —
	// rather than to ok, whose green is the "idle" state word one span over.
	{"prompts", "accent", 0},
	{"accent-dim", "accent", 0.45},
	{"accent-fg", "bg", 0},
	{"todo", "warn", 0},
	{"done", "accent", 0},
	// The agent identity slots: six hues the sidebar's AGENTS list hands out to
	// tool names, so two agents on screen at once are told apart by colour and
	// not by reading. Six rather than one-per-agent because the agent label
	// space is open-ended — detect knows ~17 binaries and the hook path accepts
	// any label a tool cares to report (see catway's normalizeAgentLabel), so a
	// key per agent would be a theme vocabulary that grows with other people's
	// software. A fixed palette collides instead, which is a legibility cost the
	// user can see, rather than a rendering gap they can't.
	//
	// The fallbacks map the slots onto the hues a sparse theme already authors.
	// Deliberately skipping warn/err: those two carry "needs you" and "broke"
	// everywhere else in the UI, and an identity that borrows them reads as an
	// alarm on a perfectly healthy agent. That leaves the six below, which is
	// most of the distinct hue a small palette has. They must be listed after
	// heading/branch/todo/done so those are resolved by the time they're read.
	{"agent-1", "accent", 0},
	{"agent-2", "done", 0},
	// agent-3 reads ws-heading rather than branch: it was derived from branch
	// when branch was a copy of the tan heading, and pointing it at the heading
	// directly keeps every sparse theme's agent-3 exactly as it was. Following
	// branch would turn it orange too, landing it on top of the orange todo mark
	// that agent-6 copies in tokyo-night and cool-blue.
	{"agent-3", "ws-heading", 0},
	{"agent-4", "heading", 0},
	{"agent-5", "ok", 0},
	{"agent-6", "todo", 0},
	{"fg-strong", "fg", 0},
	{"fg-soft", "fg", 0},
	{"fg-bright", "fg-strong", 0},
	{"chrome-fg", "fg-strong", 0},
	{"chrome-fg-dim", "fg", 0},
	{"err-bg", "panel2", 0},
	{"err-fg", "err", 0},
	// Amber *text* on a panel surface (the plugins dialog's error lines and
	// "not installed" pills). --warn itself stays the fill/edge/tint colour;
	// this is the same amber taken far enough from the panel to read as 10-11px
	// text. It copies warn verbatim because on most palettes warn already
	// holds 4.5:1 against panel2. The three built-ins where it doesn't
	// (solarized-light, corporate, solarized-dark: darkest ambers, or a dark
	// amber on a mid-dark teal) author their own. A derivation can't compute
	// one: it only copies a key, and which way to move (darker or lighter)
	// depends on the surface, not on warn.
	{"warn-fg", "warn", 0},
	// The other agent-state words as text: "idle" (ok), "done" and "blocked"
	// (err), in a pane header, a pane row's agent label and the palette's
	// agent rows. Same reasoning as warn-fg: the base hue stays the marker
	// colour (the dots, tab marks and the workspace badge, where hue is the
	// signal), and these are that hue taken far enough from the panel to read
	// as 11px text. They copy verbatim; a built-in whose base hue is under
	// 4.5:1 on any panel or header surface authors its own (most do for the
	// red, which the focused header is hardest on), and
	// TestBuiltinStateWordContrast holds every built-in to it.
	//
	// Red is err-text rather than an err-fg: err-fg was already the banner's
	// ink on err-bg, and the default theme authors it as a pale pink that
	// suits a dark red banner and would not read as "blocked" on a panel.
	{"ok-fg", "ok", 0},
	{"done-fg", "done", 0},
	{"err-text", "err", 0},
	{"hover", "fg", 0.16},
	{"sel-fill", "accent", 0.30},
	{"cm-cursor", "accent", 0.95},
	// The find bar's matches on the canvas, and the outline of the current one.
	// From warn rather than accent: the selection wash is the accent, and a match
	// that looked selected would be asking to be copied. Amber is also what a
	// find highlight is everywhere else.
	{"find-fill", "warn", 0.38},
	{"find-current", "warn", 0.95},
	{"scroll-thumb", "accent", 0.60},
	{"scroll-thumb-idle", "fg", 0.25},
}

// Keys is the full canonical key set (required + derived), sorted — the
// settings modal's row schema and the documented theme vocabulary.
func Keys() []string {
	out := append([]string(nil), requiredKeys...)
	for _, d := range derivations {
		out = append(out, d.key)
	}
	sort.Strings(out)
	return out
}

// namePattern bounds theme names the same way plugin ids are bounded: they
// become file names and CSS-adjacent identifiers, so keep them boring.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidName reports whether s is an acceptable theme name.
func ValidName(s string) bool { return namePattern.MatchString(s) }

// Validate checks a theme is renderable: a sane name and the required colors
// present. Color *values* are deliberately not validated beyond non-empty —
// any CSS color expression is welcome; render-side sanitizing keeps a stray
// value from breaking out of the <style> block.
func (t Theme) Validate() error {
	if !ValidName(t.Name) {
		return fmt.Errorf("theme name %q: want lowercase letters, digits, hyphens", t.Name)
	}
	for _, k := range requiredKeys {
		if strings.TrimSpace(t.Colors[k]) == "" {
			return fmt.Errorf("theme %s: missing required color %q", t.Name, k)
		}
	}
	return nil
}

// Normalize returns t with every canonical key present, filling absent ones
// from the derivation table. The input is not mutated. Label defaults to the
// name; a caller that needs Dark auto-detected from bg does that at load time
// (see loadFile), since a bool can't distinguish "false" from "absent" here.
func Normalize(t Theme) Theme {
	out := t
	out.Colors = maps.Clone(t.Colors)
	if out.Colors == nil {
		out.Colors = map[string]string{}
	}
	for _, d := range derivations {
		if strings.TrimSpace(out.Colors[d.key]) != "" {
			continue
		}
		src := out.Colors[d.from]
		if d.alpha > 0 {
			src = withAlpha(src, d.alpha)
		}
		out.Colors[d.key] = src
	}
	if out.Label == "" {
		out.Label = out.Name
	}
	return out
}

// Resolve picks the named theme out of themes (falling back to DefaultName,
// then to the first entry), normalizes it, and overlays the per-key user
// overrides. It returns the effective theme plus ok=false when name was
// non-empty but unknown — the caller logs, the user still gets a usable UI.
func Resolve(name string, overrides map[string]string, themes []Theme) (Theme, bool) {
	ok := true
	t, found := byName(themes, name)
	if !found {
		ok = name == "" // absent name is not an error, a missing theme is
		if t, found = byName(themes, DefaultName); !found && len(themes) > 0 {
			t = themes[0]
		}
	}
	t = Normalize(t)
	for k, v := range overrides {
		if strings.TrimSpace(v) != "" {
			t.Colors[k] = v
		}
	}
	return t, ok
}

func byName(themes []Theme, name string) (Theme, bool) {
	if name == "" {
		return Theme{}, false
	}
	for _, t := range themes {
		if t.Name == name {
			return t, true
		}
	}
	return Theme{}, false
}

// --- color math ----------------------------------------------------------------

// withAlpha renders a hex color as an rgba() with the given alpha. A value that
// isn't plain hex (already an rgba(), a named color) is returned unchanged —
// wrong alpha beats a broken declaration.
func withAlpha(hex string, alpha float64) string {
	r, g, b, ok := parseHex(hex)
	if !ok {
		return hex
	}
	return fmt.Sprintf("rgba(%d,%d,%d,%s)", r, g, b,
		strconv.FormatFloat(alpha, 'g', 3, 64))
}

// parseHex reads #rgb or #rrggbb.
func parseHex(s string) (r, g, b int, ok bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "#") {
		return 0, 0, 0, false
	}
	s = s[1:]
	switch len(s) {
	case 3:
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	case 6:
	default:
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(v >> 16), int(v >> 8 & 0xff), int(v & 0xff), true
}

// DarkBG reports whether a background color reads as dark (relative luminance
// below half) — how a file theme's absent "dark:" is auto-filled. Unparseable
// values count as dark, matching the app's dark-first history.
func DarkBG(bg string) bool {
	r, g, b, ok := parseHex(bg)
	if !ok {
		return true
	}
	// Rec. 601 luma is plenty for a binary light/dark call.
	return (299*r+587*g+114*b)/1000 < 128
}
