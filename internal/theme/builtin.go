package theme

import "maps"

// The built-in palettes. cats-green is fully hand-authored so it reproduces the
// pre-themes rendering byte-for-byte (its values are the ones the page's :root
// block and config.defaultColors historically carried); the rest author the keys where
// taste matters — surfaces, accent, state colors — and let Normalize derive the
// long tail (washes, terminal defaults, strong/soft text) so each palette stays
// readable at a glance.
//
// Order here is presentation order in the settings modal's picker.

// builtins returns fresh copies (maps and all) so callers can mutate freely.
func builtins() []Theme {
	src := []Theme{
		{
			Name: DefaultName, Label: "Cats Green", Dark: true,
			Colors: map[string]string{
				// The original GoNotes-style dark green: warm gray-green
				// surfaces, green accent.
				"bg": "#1f2420", "fg": "#d6ddd6", "accent": "#4db380", "accent-dim": "#3d4a43",
				"panel": "#242a25", "panel2": "#2b322c", "line": "#38403a", "muted": "#9db0a2",
				"chrome": "#2b322c", "chrome-focus": "#3a4a3f", "heading": "#6cbf8d",
				// Workspace group headers sit a tier below the section titles:
				// a greenish brown that separates them from both the green
				// headings above and the muted pane rows below.
				"ws-heading": "#a09a62",
				// The pane header's git branch is orange, not the tan it once
				// shared with ws-heading: it is the field a glance hunts for on
				// a wall of near-identical headers, so it takes the one hue on
				// the strip nothing else claims. Same value as the stylesheet's
				// :root fallback — this map, not that block, is what actually
				// paints the page, so the two have to move together.
				//
				// Every built-in below authors its own branch for the same
				// reason: the derivation (branch ← ws-heading) would hand each
				// of them its tan heading back. The orange is tuned per palette
				// — kept off each theme's accent/todo/warn so it stays its own
				// field, and driven dark on the light themes to hold ≥4.5:1
				// against their pale --chrome strip.
				"branch": "#ea9a4e",
				// The pane header's "prompts ▾" control: the Cats green itself,
				// the accent above. Its own key rather than a read of accent so
				// every built-in can keep it green: on the others accent is an
				// orange, a blue or a violet. 3.6:1 on the focused strip, the
				// floor TestBuiltinPromptsContrast holds every built-in to.
				"prompts": "#4db380",
				"todo":    "#f0dfa0", "ok": "#6ac47a", "warn": "#e0b64e", "err": "#e57373",
				// A sky blue rather than the old #00ccf5 cyan: at dot size that
				// cyan read as a near-neighbour of the ok green, so "finished,
				// not yet seen" and "settled" blurred together in the sidebar.
				// Pushed ~20° toward blue (hue ≈208°) it separates cleanly from
				// green while staying saturated and darker than agent-2's pastel
				// #7fb3ff, so the state dot and the identity name still differ.
				"done": "#2b9bff",
				// An idle agent with a blank conversation (fresh launch or
				// /clear): a light brown, warmer and brighter than the olive
				// ws-heading it would otherwise derive from, so the dot reads
				// as a state beside the green idle one rather than as a heading.
				"blank": "#c8a27c",
				// Amber text needs no separate shade here: #e0b64e is ~7:1 on
				// panel2 already. Authored only because this theme carries
				// the full key set.
				"warn-fg": "#e0b64e",
				// The other state words as text. The focused pane header
				// (#3a4a3f) is the lightest surface they sit on, and there the
				// base red and blue were ~3.2:1 and the green 4.4:1. Each hue
				// is held and lifted until it is 4.5:1 on that header (and so
				// higher on the panels):
				//   - green and blue keep their saturation; the green barely
				//     moves, the blue goes to a lighter sky blue;
				//   - the red also takes a 30% step toward full saturation,
				//     because lifted alone it fades to a dusty pink that no
				//     longer reads as "blocked".
				// The dots keep the base hues. The :root fallback in
				// css/01-theme.css mirrors these three values.
				"ok-fg": "#71c780", "done-fg": "#6ebbff", "err-text": "#f39e9e",
				// The six agent identity hues, hand-picked rather than derived:
				// this is the one theme required to author the full key set, and
				// identity colours only do their job if they're separated on the
				// colour wheel. Walking green → blue → lilac → rose → amber →
				// teal keeps adjacent slots distinguishable even for a red-green
				// colour-blind reader, since the run crosses blue/purple rather
				// than sitting in the green-to-red arc.
				//
				// All six are held back from the state colours they sit beside
				// (ok #6ac47a, warn #e0b64e, err #e57373, done #2b9bff): the
				// amber is browner than warn, the teal duller than done, the
				// blue paler than done. They
				// never share a span — state lives in the row's ● — but they do
				// share a row, and a name that matches a state colour invites
				// reading it as one.
				"agent-1": "#6cbf8d", "agent-2": "#7fb3ff", "agent-3": "#c99bf0",
				"agent-4": "#e6a0c4", "agent-5": "#e0955e", "agent-6": "#79cfc4",
				// The formerly-hardcoded stylesheet colors, preserved exactly.
				"fg-strong": "#e8e8e8", "fg-soft": "#dddddd", "fg-bright": "#ffffff",
				"chrome-fg": "#e6efe7", "chrome-fg-dim": "#cfe0d3", "accent-fg": "#0e1a13",
				"err-bg": "#2a1c1c", "err-fg": "#ffd7d7",
				"hover":    "rgba(255,255,255,.16)",
				"sel-fill": "rgba(88,204,140,0.30)", "cm-cursor": "rgba(122,220,170,0.95)",
				"find-fill": "rgba(224,182,78,0.38)", "find-current": "rgba(224,182,78,0.95)",
				"scroll-thumb": "rgba(122,220,170,0.6)", "scroll-thumb-idle": "rgba(255,255,255,0.25)",
				"term-fg": "#d6ddd6", "term-bg": "#1f2420",
			},
		},
		{
			Name: "darcula", Label: "Darcula", Dark: true,
			Colors: map[string]string{
				// JetBrains' classic: neutral charcoal, orange keywords-accent,
				// the string-green / number-blue as state colors.
				"bg": "#2b2b2b", "fg": "#a9b7c6", "accent": "#cc7832", "accent-dim": "#5a4a38",
				"panel": "#313335", "panel2": "#3c3f41", "line": "#45494b", "muted": "#8c8c8c",
				"chrome": "#3c3f41", "chrome-focus": "#4e5254", "heading": "#ffc66b",
				"ws-heading": "#a89a68", // the editor's olive annotation color, dimmed
				"branch":     "#f0a35e", // lighter than the #cc7832 accent so the handle and branch don't merge
				"prompts":    "#5cc58f", // Cats green lifted: #4db380 is ~3:1 on the #4e5254 focused strip
				"todo":       "#bbb529", "ok": "#629755", "warn": "#ffc66b", "err": "#ff6b68",
				"done": "#6897bb", "accent-fg": "#2b1d0e",
				// ws-heading here is olive/amber, too near the working dot to
				// stand in for the blank-conversation dot: a light brown instead.
				"blank": "#b9967a",
				// The state words as text. The greyed green and blue and the
				// red were 2.3-2.8:1 on the focused header (#4e5254). Each hue
				// is held and lifted to 4.5:1 there, taking a 30% step toward
				// full saturation on the way: lifted alone, the green and blue
				// fade to near-grey and stop reading as their states.
				"ok-fg": "#94d584", "done-fg": "#a5cae6", "err-text": "#ffb1af",
			},
		},
		{
			Name: "tokyo-night", Label: "Tokyo Night", Dark: true,
			Colors: map[string]string{
				"bg": "#1a1b26", "fg": "#c0caf5", "accent": "#7aa2f7", "accent-dim": "#3b4261",
				"panel": "#16161e", "panel2": "#1f2335", "line": "#292e42", "muted": "#565f89",
				"chrome": "#1f2335", "chrome-focus": "#33467c", "heading": "#bb9af7",
				"ws-heading": "#a89372", // the palette's one warm tone, taken down to a sign-lit tan
				"branch":     "#f5a05a", // the palette's orange, a shade off the #ff9e64 todo mark
				"prompts":    "#5cc58f", // Cats green lifted: #4db380 sits right at 3.5:1 on the #33467c focused strip
				"todo":       "#ff9e64", "ok": "#9ece6a", "warn": "#e0af68", "err": "#f7768e",
				"done": "#7dcfff", "accent-fg": "#15161e", "fg-soft": "#a9b1d6",
				// "blocked" as text: the rose red is 3.4:1 on the focused
				// header (#33467c), so it is lifted to 4.5:1 there with a
				// little more saturation. The green and cyan already pass.
				"err-text": "#fb9dae",
			},
		},
		{
			Name: "solarized-dark", Label: "Solarized Dark", Dark: true,
			Colors: map[string]string{
				"bg": "#002b36", "fg": "#93a1a1", "accent": "#268bd2", "accent-dim": "#1a4a5e",
				"panel": "#073642", "panel2": "#0a4652", "line": "#12454f", "muted": "#586e75",
				"chrome": "#0a4652", "chrome-focus": "#0f5666", "heading": "#2aa198",
				"ws-heading": "#b09a55", // solarized yellow, softened toward the base tones
				"branch":     "#e07a3c", // solarized orange lifted: #cb4b16 itself is too dim on base02
				"prompts":    "#5cc58f", // Cats green lifted off the teal focused strip
				"todo":       "#cb4b16", "ok": "#859900", "warn": "#b58900", "err": "#dc322f",
				"done": "#6c71c4", "accent-fg": "#fdf6e3", "fg-strong": "#eee8d5",
				// ws-heading here is olive/amber, too near the working dot to
				// stand in for the blank-conversation dot: a light brown instead.
				"blank": "#c09a78",
				// Solarized yellow is a mid-tone, and on base02 it is only
				// ~3:1 as text. Same hue lifted to ~5.8:1.
				"warn-fg": "#f2b700",
				// The other state words as text, for the same reason: on the
				// focused header's #0f5666 the base green, red and violet are
				// 1.8-2.6:1. Each is its hue at full saturation, lifted to
				// 4.5:1 there (5.7:1 on base02), so red and violet go to a
				// salmon and a periwinkle: no full red reaches 4.5:1 on a
				// mid-dark teal.
				"ok-fg": "#b1cc00", "err-text": "#ffa9a8", "done-fg": "#b6baff",
			},
		},
		{
			Name: "solarized-light", Label: "Solarized Light", Dark: false,
			Colors: map[string]string{
				"bg": "#fdf6e3", "fg": "#657b83", "accent": "#268bd2", "accent-dim": "#9cc3dd",
				"panel": "#eee8d5", "panel2": "#e4ddc8", "line": "#d3cbb7", "muted": "#93a1a1",
				"chrome": "#e4ddc8", "chrome-focus": "#d9d2bc", "heading": "#cb4b16",
				// Light theme: the earth tone has to go dark, not dim, to stay a
				// heading on paper — solarized yellow driven down to olive brown.
				"ws-heading": "#6f5f2a",
				// Solarized orange taken dark enough (~4.5:1 on #e4ddc8) to read
				// bold on a 19px strip; the true #cb4b16 lands near 3.4:1.
				"branch": "#a8420f",
				// Cats green taken dark for the light strip (~4.1:1 on the
				// focused #d9d2bc); #4db380 lands under 2:1 on paper.
				"prompts": "#1a6e44",
				"todo":    "#b58900", "ok": "#859900", "warn": "#b58900", "err": "#dc322f",
				"done": "#6c71c4", "accent-fg": "#fdf6e3",
				// Blank-conversation dot: a light brown would vanish on paper,
				// so it goes to a mid brown (~5:1 on #e4ddc8), redder than the
				// olive ws-heading so the two don't read as one colour.
				"blank": "#8a5a32",
				// The same yellow as text lands near 2.4:1 on the base2
				// panels. Same hue taken dark (~5.7:1 on #e4ddc8).
				"warn-fg": "#694f00",
				// The other state words as text (2.1-3.8:1 as authored), taken
				// dark to 4.6:1 on the focused header (#d9d2bc). The green also
				// moves a little toward green (hue 76 from 68), so "idle"
				// stays apart from the #694f00 "working" beside it.
				"ok-fg": "#486200", "err-text": "#ac1f1d", "done-fg": "#484eb3",
				"fg-strong": "#073642", "fg-bright": "#002b36",
				"err-bg": "#f6d7cd", "err-fg": "#a4321f",
			},
		},
		{
			Name: "super-warm", Label: "Super Warm", Dark: true,
			Colors: map[string]string{
				// Cozy ember room: brown-black surfaces, amber accent, muted
				// teal as the one cool pop (done) so it stays legible as "new".
				"bg": "#201a14", "fg": "#e8dcc8", "accent": "#e0a458", "accent-dim": "#4a3d2c",
				"panel": "#262019", "panel2": "#2e2620", "line": "#3e342a", "muted": "#a89a80",
				"chrome": "#2e2620", "chrome-focus": "#4a3d30", "heading": "#d4915e",
				"ws-heading": "#a8845c", // the ember heading, one step back from the fire
				"branch":     "#f28b3a", // redder and hotter than the amber accent/warn it sits among
				"prompts":    "#4db380", // the Cats green itself; it holds on both header surfaces
				"todo":       "#f0d090", "ok": "#a8c080", "warn": "#e8b04e", "err": "#e57360",
				"done": "#7ec8c0", "accent-fg": "#201505",
				// "blocked" as text: the ember red is 3.5:1 on the focused
				// header (#4a3d30); lifted to 4.5:1 there, a coral.
				"err-text": "#f19181",
			},
		},
		{
			Name: "cool-blue", Label: "Cool Blue", Dark: true,
			Colors: map[string]string{
				// Nordic: slate blue-grays, frost cyan accent, aurora states.
				"bg": "#262b36", "fg": "#d8dee9", "accent": "#88c0d0", "accent-dim": "#3f4d59",
				"panel": "#2e3440", "panel2": "#3b4252", "line": "#434c5e", "muted": "#7b88a1",
				"chrome": "#3b4252", "chrome-focus": "#4c566a", "heading": "#81a1c1",
				"ws-heading": "#ab9683", // driftwood: the aurora orange pulled most of the way to gray
				"branch":     "#e8a060", // the aurora orange brightened past the #d08770 todo mark
				"prompts":    "#62cc95", // Cats green lifted: #4db380 is under 3:1 on the slate focused strip
				"todo":       "#d08770", "ok": "#a3be8c", "warn": "#ebcb8b", "err": "#bf616a",
				"done": "#b48ead", "accent-fg": "#16242a",
				// The state words as text. The focused header (#4c566a) is a
				// mid slate, and on it the aurora green, purple and red were
				// 3.6, 2.6 and 1.8:1. Lifting each to 4.5:1 there leaves the
				// green a pale lime, but drives the purple (hue 311) and the
				// red (hue 354) to two near-identical pale pinks, so "done"
				// and "blocked" would read as one colour. These two also move
				// hue, apart from each other: done to a lavender (hue 275)
				// and blocked to a salmon (hue 8). Both are still recognisably
				// their aurora colours. At their own hues, anything light
				// enough for 4.5:1 there is pink.
				"ok-fg": "#aed88b", "done-fg": "#dac3eb", "err-text": "#f2c0b8",
			},
		},
		{
			Name: "dark-game", Label: "Dark Game", Dark: true,
			Colors: map[string]string{
				// Arcade CRT: near-black violet surfaces, phosphor-green accent,
				// magenta headings, neon state colors.
				"bg": "#0e0e14", "fg": "#d0d0e0", "accent": "#39ff14", "accent-dim": "#1d4a1d",
				"panel": "#14141c", "panel2": "#1b1b26", "line": "#2c2c3c", "muted": "#7a7a95",
				"chrome": "#1b1b26", "chrome-focus": "#2a2a44", "heading": "#ff2d95",
				"ws-heading": "#b39a4e", // the other CRT phosphor: amber, at rest
				"branch":     "#ff7a1a", // neon orange, halfway between the warn amber and the err red
				"prompts":    "#4db380", // the Cats green itself, clear of the #39ff14 neon accent
				"todo":       "#ffe14d", "ok": "#5fe86a", "warn": "#ffb020", "err": "#ff3860",
				"done": "#00e5ff", "accent-fg": "#041008",
				// ws-heading here is olive/amber, too near the working dot to
				// stand in for the blank-conversation dot: a light brown instead.
				"blank": "#c49f7c",
				// "blocked" as text: the neon red is 4.0:1 on the focused
				// header (#2a2a44); the same red lifted just to 4.5:1.
				"err-text": "#ff5778",
			},
		},
		{
			Name: "dark-city", Label: "Dark City", Dark: true,
			Colors: map[string]string{
				// Night skyline: deep indigo, neon purple accent, signage pinks
				// and teals.
				"bg": "#12101c", "fg": "#d8d4ee", "accent": "#a277ff", "accent-dim": "#3d3260",
				"panel": "#171526", "panel2": "#1e1b30", "line": "#302b48", "muted": "#8580a8",
				"chrome": "#1e1b30", "chrome-focus": "#35305a", "heading": "#f694ff",
				"ws-heading": "#a8936f", // sodium streetlight under the neon
				"branch":     "#ff8c42", // orange neon sign, clear of the #ffb454 warn and #ff6767 err
				"prompts":    "#4db380", // the Cats green itself; it holds on both header surfaces
				"todo":       "#ffe073", "ok": "#5df0a6", "warn": "#ffb454", "err": "#ff6767",
				"done": "#82e2ff", "accent-fg": "#140a24",
				// "blocked" as text: the sign red is 4.3:1 on the focused
				// header (#35305a); the same red lifted just to 4.5:1.
				"err-text": "#ff7171",
			},
		},
		{
			Name: "corporate", Label: "Corporate", Dark: false,
			Colors: map[string]string{
				// Clean office light: cool gray surfaces, restrained blue
				// accent, ledger-toned states.
				"bg": "#f7f8fa", "fg": "#333a45", "accent": "#2f6fd0", "accent-dim": "#a8c4ea",
				"panel": "#eef0f4", "panel2": "#e4e7ed", "line": "#d0d5de", "muted": "#6b7684",
				"chrome": "#e4e7ed", "chrome-focus": "#d3dae6", "heading": "#3b5bab",
				// Light theme: dark olive brown, the ledger amber taken down far
				// enough to hold a heading against the near-white panel.
				"ws-heading": "#6f6a4e",
				// Burnt orange, dark enough (~4.7:1 on #e4e7ed) for the light
				// strip and redder than the #b07800 warn amber.
				"branch": "#a8480c",
				// Cats green taken dark for the light strip, as in solarized-light.
				"prompts": "#1a6e44",
				"todo":    "#9a6700", "ok": "#1e8e5a", "warn": "#b07800", "err": "#cc3d3d",
				"done": "#0e8a9e", "accent-fg": "#ffffff",
				// Blank-conversation dot, taken to a mid brown for the light
				// panels for the same reason as solarized-light's.
				"blank": "#8a5a32",
				// The ledger amber as text is ~3:1 on #e4e7ed; taken dark
				// to ~6:1, and darker than the #9a6700 todo mark.
				"warn-fg": "#734e00",
				// The ledger green, red and teal as text are 2.9-4.3:1; each
				// taken dark to 4.6:1 on the focused header (#d3dae6).
				"ok-fg": "#166a43", "err-text": "#ad2e2e", "done-fg": "#0a6776",
				"fg-strong": "#14181f", "fg-bright": "#000000",
				"err-bg": "#f5dada", "err-fg": "#a02c2c",
			},
		},
	}
	out := make([]Theme, len(src))
	for i, t := range src {
		t.Source = SourceBuiltin
		t.Colors = cloneColors(t.Colors)
		out[i] = t
	}
	return out
}

func cloneColors(m map[string]string) map[string]string { return maps.Clone(m) }

// BuiltIns returns the built-in themes in presentation order, fresh copies.
func BuiltIns() []Theme { return builtins() }
