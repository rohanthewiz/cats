// The workspace settings dialog's patch (27-dialogs.js wsSettingsPatch and the
// env helpers it uses): what a save sends to workspace.settings.
//
// The property worth pinning is that a save sends ONLY what changed.
// workspace.settings is a patch so that two clients never undo each other, and
// a dialog that re-sent every field would throw that away — saving the remote
// from one window would reset the start directory another window had just
// set. The env box is the delicate one: its text is rebuilt from a map, so an
// untouched box has to be recognised as untouched before anything is parsed.

import { loadFns, eq, ok, report } from "./testutil.mjs";

const { wsSettingsPatch, envText, parseEnvText, sameEnv } = loadFns({
  files: ["27-dialogs.js"],
  names: ["wsSettingsPatch", "envText", "parseEnvText", "sameEnv"],
});

// draftOf is the dialog's own opening state for w: what a save with nothing
// touched submits.
const draftOf = (w) => ({
  other: !!w.dev_branch, branch: w.dev_branch || "",
  remote: w.sync_remote || "",
  idle: w.idle_agents === "park" ? "park" : "leave",
  startDir: w.start_dir || "",
  envText: envText(w.env),
});

const plain = { id: "w2", name: "cats" };
const configured = {
  id: "w2", name: "cats",
  dev_branch: "develop", sync_remote: "upstream", idle_agents: "park",
  start_dir: "web", env: { NODE_ENV: "development", A: "x=y" },
};

// --- env text --------------------------------------------------------------

eq(envText(undefined), "", "no env: an empty box");
eq(envText({ B: "2", A: "1" }), "A=1\nB=2", "one KEY=VALUE per line, sorted");
eq(parseEnvText(""), { env: {} }, "an empty box is no variables");
eq(parseEnvText("A=1\n\n  B=two words  \nC=a=b\nD="), { env: { A: "1", B: "two words", C: "a=b", D: "" } },
  "blank lines skipped, lines trimmed, '=' allowed in a value, an empty value kept");
ok(sameEnv(parseEnvText(envText(configured.env)).env, configured.env), "envText round-trips through parseEnvText");
ok(/line 2/.test(parseEnvText("A=1\nNOPE").error), "a line with no '=' is refused, by number");
ok(/line 1/.test(parseEnvText("=x").error), "so is one with no name");
ok(/twice/.test(parseEnvText("A=1\nA=2").error), "a name given twice is refused");
ok(sameEnv({ A: "1" }, { A: "1" }) && sameEnv({}, undefined), "same content; a missing map is an empty one");
ok(!sameEnv({ A: "1" }, { A: "2" }) && !sameEnv({ A: "1" }, { A: "1", B: "2" }), "a changed or extra variable differs");

// --- only what changed is sent ----------------------------------------------

eq(wsSettingsPatch(plain, draftOf(plain)), { params: { id: "w2" }, changes: [] },
  "an untouched dialog on a default workspace sends nothing");
eq(wsSettingsPatch(configured, draftOf(configured)), { params: { id: "w2" }, changes: [] },
  "an untouched dialog on a configured workspace sends nothing either");

{
  const d = { ...draftOf(configured), remote: "  origin " };
  eq(wsSettingsPatch(configured, d).params, { id: "w2", sync_remote: "origin" },
    "one field edited: that field alone, trimmed");
}
{
  const d = { ...draftOf(plain), idle: "park" };
  eq(wsSettingsPatch(plain, d).params, { id: "w2", idle_agents: "park" }, "idle agents set to park");
  const back = { ...draftOf(configured), idle: "leave" };
  eq(wsSettingsPatch(configured, back).params, { id: "w2", idle_agents: "leave" },
    "set back to leave, spelled out (the server stores it as the default)");
}
{
  const d = { ...draftOf(configured), other: false };
  eq(wsSettingsPatch(configured, d).params, { id: "w2", dev_branch: "" }, "branch back to automatic");
  const empty = { ...draftOf(plain), other: true, branch: "  " };
  ok(/branch name/.test(wsSettingsPatch(plain, empty).error), "'other' with no name is the dialog's own refusal");
}
{
  const d = { ...draftOf(configured), startDir: "" };
  eq(wsSettingsPatch(configured, d).params, { id: "w2", start_dir: "" }, "start dir cleared");
}

// --- env --------------------------------------------------------------------

{
  // Same variables, typed in a different order: nothing to send.
  const d = { ...draftOf(configured), envText: "NODE_ENV=development\nA=x=y\n" };
  eq(wsSettingsPatch(configured, d).params, { id: "w2" }, "a reordered env is not a change");
}
{
  const d = { ...draftOf(configured), envText: "NODE_ENV=production" };
  const p = wsSettingsPatch(configured, d);
  eq(p.params, { id: "w2", env: { NODE_ENV: "production" } }, "the whole set is sent, the removed line included");
  eq(p.changes, ["env: 1 variable"], "and named in the toast");
}
{
  const d = { ...draftOf(configured), envText: "" };
  eq(wsSettingsPatch(configured, d).params, { id: "w2", env: {} }, "an emptied box clears the env with {}");
}
{
  const d = { ...draftOf(plain), envText: "BAD LINE", remote: "upstream" };
  const p = wsSettingsPatch(plain, d);
  ok(p.error && !p.params, "a bad env line refuses the whole save, the good field with it");
}

report("wssettings");
