  // ---- Rename dialogs + close confirms (WS8): tab/workspace finally wired ----
  // Reachable from a sidebar row for any pane in the session, so the handle and
  // the prefilled name fall back to the pane.list snapshot when the pane is not on
  // screen and has no local state.
  function renamePane(id) {
    const p = panes.get(id), pi = paneInv.find((x) => x.pane === id);
    dialogInput({
      title: "rename pane " + paneRef((p && p.pub) || (pi && pi.handle), id),
      value: (p && p.info ? p.title : (pi && (pi.name || pi.title))) || "",
      hint: "enter saves · empty clears the custom name · esc cancels",
      onSubmit: (name) => sendCmd("pane.rename", { pane: id, name }),
    });
  }
  function renameTab(t) {
    dialogInput({
      title: "rename tab " + t.num,
      value: t.name === String(t.num) ? "" : t.name,
      hint: "enter saves · empty reverts to the tab number · esc cancels",
      onSubmit: (name) => sendCmd("tab.rename", { num: t.num, name }),
    });
  }
  // newWorkspace: name the workspace and pick where it starts up front, instead
  // of making the user create it and then fix both. Either field may be left
  // empty: no name keeps auto-naming (the label follows the workspace's cwd),
  // and a cleared start path starts the workspace in the user's home directory —
  // the escape hatch for a session whose default cwd is somewhere useless. The
  // path is prefilled with the focused pane's live cwd, the same neighbour
  // inheritance new tabs and splits use, so the common case is still one Enter,
  // and the field is a picker (attachPathPicker) for every case that is not:
  // recent directories and real subdirectory completion, so choosing where a
  // workspace lives never means typing a path from memory.
  //
  // The third field starts a plugin in the workspace as it opens. A workspace is
  // usually opened *to do something* — the same reflex that has the user reach
  // for the plugins dialog immediately after — and the plugin's own scoping makes
  // the pairing more than a keystroke saved: a plugin like cats-todo keys its
  // state off the directory it wakes up in, so starting it from here (with the
  // workspace's start path already chosen above) is the only way to launch it
  // against the new project without first switching to the workspace and waiting
  // for a pane cwd to report.
  //
  // The roster comes from plugin.list, one round trip before the dialog opens,
  // for the same reason openPluginsDialog takes one: the browser holds no plugin
  // state, and a stale list would offer actions that no longer resolve. A failed
  // or empty list drops the field rather than the dialog — plugins are an extra
  // here, and creating a workspace must not depend on the plugin host being
  // healthy.
  function newWorkspace() {
    sendCmdAwait("plugin.list", {}, (res) => {
      const runners = res.ok ? pluginRunners((res.data || {}).plugins || []) : [];
      openNewWorkspaceDialog(runners);
    });
  }

  // pluginRunners flattens the plugin list into the one-line choices a picker
  // offers: every action of every working plugin, labelled by plugin when that
  // is the whole story and by plugin + action when a plugin ships more than one.
  // Broken plugins are left out — their argv did not resolve, so offering them
  // is offering a tab that fails on spawn.
  function pluginRunners(plugins) {
    const runners = [];
    for (const p of plugins) {
      if (p.broken) continue;
      const actions = p.actions || [];
      for (const a of actions) {
        const label = actions.length === 1 ? p.id : p.id + " — " + (a.title || a.id);
        runners.push({ label, plugin: p, action: a });
      }
    }
    return runners;
  }

  // repoSpec previews what the server will make of a typed repository — the
  // URL it clones and the folder name the checkout takes — so the dialog can
  // say where a clone is about to land before it starts. It mirrors
  // gitclone.Resolve (the authority; this is only a preview): a bare
  // "owner/repo", or "github.com/owner/repo", is GitHub over https, and
  // anything else is a URL or path passed to git as typed. null = not a
  // repository yet, the normal state of one half-way through being typed.
  function repoSpec(text) {
    const s = (text || "").trim();
    if (!s || s.startsWith("-")) return null;
    const colon = s.indexOf(":"), slash = s.indexOf("/");
    const scp = colon > 0 && (slash < 0 || colon < slash);
    let url = s;
    if (!s.includes("://") && !scp && !/^[.~/]/.test(s)) {
      const m = /^(?:github\.com\/)?(\w[\w.-]*)\/(\w[\w.-]*?)(?:\.git)?\/?$/i.exec(s);
      if (!m) return null;
      url = "https://github.com/" + m[1] + "/" + m[2] + ".git";
    }
    const name = url.replace(/\/+$/, "").replace(/\.git$/, "").replace(/\/+$/, "").split(/[/:]/).pop();
    if (!name || name === "." || name === "..") return null;
    return { url, name };
  }

  function openNewWorkspaceDialog(runners) {
    // With a repo, the start path is where the clone goes *into*, and the
    // prefill — the directory the user is standing in, usually a project of
    // its own — is exactly where a second project should not be cloned. So
    // while the path is still that untouched prefill, typing a repo moves it up
    // one level (the new project lands beside the current one) and clearing
    // the repo moves it back. A path the user has edited is theirs and is left
    // alone either way.
    const cwd = focusedPaneCwd();
    const cwdParent = cwd.replace(/\/+$/, "").replace(/\/[^/]*$/, "") || (cwd ? "/" : "");
    const defaultHint = "↑↓ picks a directory · tab drills in · enter creates · esc cancels";
    const fields = [
      { label: "name", value: "", placeholder: "optional — auto-named after the start directory" },
      { label: "start path", value: cwd, placeholder: "empty starts in your home directory", pick: true },
      {
        label: "from repo",
        value: "",
        placeholder: "optional — user/repo (GitHub) or a git URL, cloned into the start path",
        onChange: (text, rows, ui) => {
          const path = rows[1], typed = !!text.trim();
          const swap = (from, to) => {
            if (!from || path.input.value !== from) return;
            path.input.value = to;
            if (path.picker) path.picker.refresh();
          };
          if (typed) swap(cwd, cwdParent); else swap(cwdParent, cwd);
          const spec = repoSpec(text);
          ui.setHint(spec
            ? "clones " + spec.url + " into a new " + spec.name + "/ folder under the start path"
            : (typed ? "from repo: user/repo for GitHub, or a full git URL" : defaultHint));
        },
      },
    ];
    // The host a workspace is pinned to is where every pane created in it runs,
    // so it belongs in the dialog that creates it rather than being re-chosen at
    // each split. Offered only when there is a choice to make.
    //
    // Choosing another host changes what the start path means: it is a path on
    // that machine. A host whose cathost can list its own directories completes
    // it there — the picker keeps working, against the right filesystem — and
    // one that cannot loses the picker and says whose disk the text will be read
    // against. Either way a prefilled local cwd is a wrong path there, so it is
    // cleared on the way out.
    let hostIdx = -1; // -1 = no host field, so its slot is never read below
    if (multiHost()) {
      hostIdx = fields.length;
      fields.push({
        label: "host",
        value: (hostItems.find((h) => h.is_default) || hostItems[0] || {}).id || "",
        choices: hostItems.map((h) => ({
          value: h.id,
          label: (h.label || h.id) + (h.connected ? "" : " (offline)"),
        })),
        onChange: (id, rows) => {
          const h = hostItems.find((x) => x.id === id);
          const local = !h || !!h.local;
          const lists = !h || !!h.lists_dirs;
          const path = rows[1];
          if (path.picker) {
            // Point it first, switch it on second: enabling re-renders, and a
            // render against the old machine's cache would flash the wrong
            // directories before the first reply for the new one lands.
            path.picker.setHost(local ? "" : id);
            path.picker.setEnabled(lists);
          }
          path.input.placeholder = local
            ? "empty starts in your home directory"
            : (lists
              ? "path on " + (h.label || h.id) + " — empty starts in that host's home directory"
              : "path on " + (h.label || h.id) + " — empty starts where that host starts panes");
          if (!local && path.input.value && (path.input.value === cwd || path.input.value === cwdParent)) path.input.value = "";
        },
      });
    }
    // The runner is passed by index, dialogFields carrying strings only. "" is
    // the default option, so an untouched dialog behaves exactly as before.
    const plugIdx = fields.length;
    if (runners.length) {
      fields.push({
        label: "start plugin",
        value: "",
        choices: [{ value: "", label: "none" }].concat(
          runners.map((r, i) => ({ value: String(i), label: r.label })),
        ),
      });
    }
    dialogFields({
      title: "new workspace",
      fields,
      hint: defaultHint,
      submitLabel: "create",
      // Read by index rather than by positional parameters: two of the fields
      // are conditional (host, plugin), so their slots move. sel is "" for
      // "none" and undefined when the field was dropped; the truthiness test
      // covers both, and "0" — a real index — is a truthy string, so the first
      // plugin in the list is not swallowed by it.
      onSubmit: (...vs) => {
        const sel = vs[plugIdx];
        createWorkspace(vs[0], vs[1], sel ? runners[Number(sel)] : null, hostIdx < 0 ? "" : vs[hostIdx], vs[2]);
      },
    });
  }

  // createWorkspace sends workspace.create, turning its one recoverable failure
  // into an offer: a start path that does not exist re-opens as a confirm that
  // retries with mkdir set, so pointing a new workspace at a folder that is not
  // there yet costs one extra Enter instead of a trip to a shell. Same two-step
  // escalation shape as confirmRemoveWorktree — the first attempt never carries
  // the side effect, and the server keys the offer by its "no such directory"
  // error rather than the UI guessing at the disk from a stale picker cache.
  // runner (optional) is a {plugin, action} from the dialog's plugin field,
  // started in the workspace once it exists — see startPluginInWorkspace. It
  // rides both attempts because the mkdir retry is the *same* create: a user who
  // asked for a plugin and then confirmed the folder still asked for the plugin.
  // host (optional) pins the workspace to a cathost — every pane created in it
  // then runs there. It rides the mkdir retry for the same reason the runner
  // does: it is the same create, and the server reads the path against the host
  // it was given (a remote path is never stat'ed here, so the mkdir escalation
  // simply never fires for one).
  // repo (optional) clones a repository first and starts the workspace in the
  // checkout; path is then the folder the clone goes into, and the missing-
  // folder offer is about that parent. The command only answers once the clone
  // is done — seconds at least — so the wait is announced: a dialog that closes
  // into nothing for ten seconds reads as a create that did not happen.
  // When the destination was already a checkout of that repository the server
  // opens it without cloning (res.data.reused), and that is said out loud: the
  // "cloning …" toast promised fresh files, and a workspace on whatever is
  // already checked out there — local edits, an old branch — must not pass for
  // them.
  function createWorkspace(name, path, runner, host, repo) {
    repo = (repo || "").trim();
    const params = { name, path, host };
    if (repo) params.repo = repo;
    const created = (res) => {
      const data = res.data || {};
      if (repo && data.reused) toast(repo + " was already checked out there — opened the existing checkout (nothing was cloned or fetched)");
      if (!runner) return;
      startPluginInWorkspace(runner, data.id);
    };
    const cloning = () => { if (repo) toast("cloning " + repo + " — the workspace opens when it lands"); };
    cloning();
    sendCmdAwait("workspace.create", params, (res) => {
      if (res.ok) { created(res); return; }
      const err = res.error || "";
      if (err.startsWith("no such directory: ")) {
        dialogConfirm({
          title: "create folder?",
          message: err.slice("no such directory: ".length) +
            (repo ? " does not exist — create it and clone into it?"
              : " does not exist — create it and start the workspace there?"),
          confirmLabel: "create folder",
          onConfirm: () => {
            cloning();
            sendCmdAwait("workspace.create", { ...params, mkdir: true }, (r2) => {
              if (!r2.ok) { toast("new workspace: " + (r2.error || "unknown"), { ms: FAIL_TOAST_MS }); return; }
              created(r2);
            });
          },
        });
      } else {
        // Held for FAIL_TOAST_MS: this is the toast that says the "cloning …"
        // announcement came to nothing ("already exists: …", an auth failure),
        // and at four seconds it was easy to miss after the wait.
        toast("new workspace: " + (err || "unknown"), { ms: FAIL_TOAST_MS });
      }
    });
  }

  // startPluginInWorkspace launches an action in a workspace named by id — the
  // one workspace.create just returned, which is why the result's id is read
  // here at all (the browser otherwise ignores it and follows the layout
  // broadcast). Sending the id rather than relying on "the new workspace is now
  // active" keeps the launch correct if anything focuses elsewhere in between.
  //
  // Deliberately no cwd, where pluginRunAction sends the focused pane's: the
  // point of this launch is the workspace that was just created, so the tab
  // should inherit *that* workspace's directory. tab.create does exactly that on
  // its own — the new workspace's root pane is the neighbor it inherits from —
  // and the focused pane's cwd would be the old workspace's, the one directory
  // this must not use.
  function startPluginInWorkspace(runner, wsID) {
    const params = { command: runner.action.argv, env: runner.plugin.env || {} };
    if (wsID) params.workspace = wsID;
    sendCmdAwait("tab.create", params, (res) => {
      if (!res.ok) toast("plugin run failed: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS });
    });
  }
  function renameWorkspace(w) {
    dialogInput({
      title: "rename workspace " + (w.name || w.id),
      value: w.name,
      hint: "enter saves · empty reverts to auto-naming · esc cancels",
      onSubmit: (name) => sendCmd("workspace.rename", { id: w.id, name }),
    });
  }
  // toggleWorkspaceLock flips a workspace between open and closed to plugins and
  // agents. No confirm either way: nothing is destroyed, the sidebar row shows
  // the result immediately (the server rebroadcasts the layout), and the toast
  // says which state was just entered — locking is a thing you do *to be able to
  // work*, so it should cost one click.
  function toggleWorkspaceLock(w) {
    const locked = !w.locked;
    sendCmdAwait("workspace.lock", { id: w.id, locked }, (res) => {
      if (!res.ok) { toast("workspace lock: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS }); return; }
      toast((w.name || w.id) + (locked ? " locked — no plugins or agents" : " unlocked"));
    });
  }
  // ---- Tab pin (tab.pin) ----
  //
  // setTabPinned pins or unpins a tab. Awaited so a refusal (an unknown tab,
  // after a close from another window) says so; the success toast states the
  // consequence, since "pinned" alone does not say that clean now skips it.
  function setTabPinned(t, pinned) {
    sendCmdAwait("tab.pin", { num: t.num, pinned }, (res) => {
      if (!res.ok) { toast((pinned ? "pin" : "unpin") + " tab: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS }); return; }
      toast("tab " + t.name + (pinned ? " pinned — it cannot be closed, and clean leaves it alone" : " unpinned"));
    });
  }
  // ---- Clean / sleep / wake (workspace.clean / workspace.sleep / workspace.wake) ----
  //
  // cleanWorkspace closes a workspace's idle panes; sleepWorkspace closes all of
  // them and keeps the workspace in the list with no terminal. Both leave busy
  // panes alone, and both leave an IDLE agent alone unless told to park it —
  // an agent's context is the one thing in an idle pane worth more than the
  // resources it costs. The server decides what is idle (it can see the
  // foreground job and the agent state); the client only says which mode.
  //
  // No confirm on clean: nothing busy is touched, and the result toast says
  // exactly what went. Sleep asks first, since it closes every pane, and that
  // same prompt is where the agent mode is chosen — but the refusal case
  // (something still busy) is the server’s, and its message names the panes
  // in the way, so the dialog does not try to predict it.
  //
  // Every browser path names its mode. "" on the wire means "the workspace's
  // idle-agents setting", which is right for a CLI or a plugin with no
  // question to ask but wrong for a menu row whose label promises one
  // behaviour — "close idle panes" must leave agents even in a workspace whose
  // default is park. So the plain row sends "leave".
  function cleanWorkspace(w, agents) {
    sendCmdAwait("workspace.clean", { id: w.id, agents: agents || "leave" }, (res) => {
      if (!res.ok) { toast("clean workspace: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS }); return; }
      toast(cleanSummary(w, res.data));
    });
  }
  // One entry point, not one per mode: what to do with idle agents is a
  // property of *this* sleep, not a second command, so it is asked inside the
  // gate the user already has to pass rather than doubled into the menu above
  // it. The choice field carries the two values the server understands
  // ("leave" and "park"), opens on the workspace's own idle-agents setting,
  // and each option says what it costs — the plain one can be refused, the
  // parking one spends time writing the agents out. The mode is always sent
  // spelled out, for cleanWorkspace's reason.
  function sleepWorkspace(w) {
    const name = (w.name || w.id) + " (" + w.id + ")";
    dialogFields({
      title: "sleep workspace",
      fields: [{
        label: "idle agents",
        value: w.idle_agents === "park" ? "park" : "leave",
        choices: [
          { value: "leave", label: "leave them — refuse if anything is still running" },
          { value: "park", label: "park them — resume on wake" },
        ],
      }],
      hint: "every pane closes · " + name + " keeps its name, flag and todos, and wakes with a fresh shell",
      submitLabel: "sleep",
      onSubmit: (agents) => sendCmdAwait("workspace.sleep", { id: w.id, agents: agents || "leave" }, (res) => {
        if (!res.ok) { toast("sleep workspace: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS }); return; }
        toast(cleanSummary(w, res.data));
      }),
    });
  }
  function wakeWorkspace(w) {
    sendCmdAwait("workspace.wake", { id: w.id }, (res) => {
      if (!res.ok) { toast("wake workspace: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS }); return; }
      toast((w.name || w.id) + " awake");
    });
  }
  // cleanSummary phrases a clean/sleep result: "w2 asleep — 3 panes closed, 1
  // agent parked", or "w2: 2 panes closed, 1 kept". Zero counts are left out;
  // an empty result (nothing to do) still says so rather than showing nothing.
  function cleanSummary(w, d) {
    d = d || {};
    const parts = [];
    if (d.closed) parts.push(nOf(d.closed, "pane") + " closed");
    if (d.parked) parts.push(nOf(d.parked, "agent") + " parked");
    if (d.sent) parts.push("command sent to " + nOf(d.sent, "agent"));
    if (d.kept) parts.push(nOf(d.kept, "pane") + " kept");
    if (d.pinned) parts.push(nOf(d.pinned, "pinned tab") + " skipped");
    const name = w.name || w.id;
    if (d.asleep) return name + " asleep" + (parts.length ? " — " + parts.join(", ") : "");
    return name + ": " + (parts.length ? parts.join(", ") : "nothing to clean");
  }
  // ---- Flags (workspace.flag / pane.flag) ----
  //
  // One sender for both commands: a target names the command and the params that
  // address its subject (see paneFlagTarget / wsFlagTarget), so nothing below
  // has to know whether it is flagging a workspace or a pane.
  //
  // No confirm on any path, clearing included — nothing is destroyed, the mark
  // appears or vanishes from four lists at once, and the toast says which just
  // happened. A flag is something you set in passing; making it cost a dialog
  // would mean it doesn't get set.
  function sendFlag(target, kind, note) {
    sendCmdAwait(target.cmd, { ...target.params, kind, note: note || "" }, (res) => {
      if (!res.ok) { toast("flag: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS }); return; }
      if (!kind) { toast(target.label + " unflagged"); return; }
      // The glyph goes in the toast, not just the name: it is what the user is
      // about to go looking for in the sidebar, so the toast doubles as "this is
      // the mark you just made".
      const f = { kind, note };
      toast(target.label + " flagged " + flagGlyph(f) + " " + flagLabel(f) + (note ? " — " + note : ""));
    });
  }

  // editFlagNote changes the note without touching the kind — the second half of
  // the one-click flagging in the menu. Only reachable on a flagged subject, so
  // target.flag is always there.
  function editFlagNote(target) {
    const cur = target.flag;
    dialogInput({
      title: "note for " + flagGlyph(cur) + " " + flagLabel(cur) + " on " + target.label,
      value: cur.note,
      hint: "enter saves · empty clears the note but keeps the flag · esc cancels",
      onSubmit: (note) => sendFlag(target, cur.kind, note),
    });
  }

  // openFlagDialog is the full form: pick a kind (or invent a glyph) and write a
  // note in one go.
  //
  // The glyph field only exists for the "custom glyph" choice, and is hidden
  // otherwise rather than being a permanent third row that means nothing five
  // times out of six. onChange fires once on open, so the field starts in the
  // right state — a dialog opened on a subject that already wears a custom glyph
  // shows it.
  // A sentinel no real kind can collide with: it has a space in it, and the
  // server refuses any kind containing whitespace (flags.ParseKind), so this can
  // never be mistaken for a value worth sending.
  const FLAG_CUSTOM = "custom glyph";
  //
  // presetKind, when given, is the kind the chooser opens on, overriding the
  // subject's current one — the flag menu's "note…" row passes "note", since
  // choosing that row is choosing the kind. The note field still starts from
  // whatever note the subject already carries, so re-kinding a flag to a note
  // does not throw away what was written on it.
  function openFlagDialog(target, presetKind) {
    const cur = target.flag;
    const named = cur && FLAG_BY_KIND.has(cur.kind);
    let startKind = cur ? (named ? cur.kind : FLAG_CUSTOM) : FLAG_DEFS[0].kind;
    if (presetKind && FLAG_BY_KIND.has(presetKind)) startKind = presetKind;
    const choices = FLAG_DEFS.map((d) => ({ value: d.kind, label: d.glyph + "  " + d.label + " — " + d.meaning }));
    choices.push({ value: FLAG_CUSTOM, label: "custom glyph…" });
    dialogFields({
      title: "flag " + target.label,
      submitLabel: "flag",
      hint: "enter saves · esc cancels · clear the flag from the row's menu",
      fields: [
        {
          label: "flag", choices,
          value: startKind,
          onChange: (v, rows) => {
            // rows[1] is the glyph field; its .field wrapper is what carries the
            // label, so hiding the wrapper hides the whole row.
            const wrap = rows[1].input.parentElement;
            wrap.style.display = v === FLAG_CUSTOM ? "" : "none";
          },
        },
        { label: "glyph", value: cur && !named ? cur.kind : "", placeholder: "any single character, e.g. 🍕" },
        { label: "note", value: cur ? cur.note : "", placeholder: "optional — what you want to remember" },
      ],
      onSubmit: (kind, glyph, note) => {
        // The server validates the glyph (flags.ParseKind) rather than this
        // dialog, so the CLI and the browser refuse exactly the same things with
        // exactly the same words. All that happens here is the substitution.
        const k = kind === FLAG_CUSTOM ? glyph.trim() : kind;
        if (!k) { toast("flag: no glyph given"); return; }
        sendFlag(target, k, note);
      },
    });
  }

  // ---- Workspace settings (workspace.settings) ----
  //
  // One dialog for every per-workspace preference, opened from the row's
  // "settings…":
  //
  //   development branch  ┐ the pair the row's sync dot compares
  //   sync remote         ┘
  //   idle agents         what clean / sleep do with idle agents by default
  //   new tabs open in    the start directory for new tabs
  //   env for new panes   extra environment, KEY=VALUE per line
  //
  // The branch is a choice first and a text box second. Nearly every project's
  // answer is "master / main", the automatic default, so that is one option
  // and no typing; "other" reveals the box for the projects whose trunk is
  // called something else. The box is hidden rather than disabled when it does
  // not apply — the flag dialog's custom-glyph row is the precedent — so the
  // common case reads as a single question. The remote, the start directory
  // and the env are plain boxes whose empty value IS the default, which the
  // placeholder spells out.
  //
  // Saving sends only what changed (wsSettingsPatch). workspace.settings is a
  // patch, and a dialog that re-sent every field would undo whatever another
  // window or `catctl set-ws` changed while it sat open.
  //
  // draft, when given, re-opens the dialog on what the user had chosen and
  // typed — {other, branch, remote, idle, startDir, envText}: the dialog closes
  // on submit, so a value the server refuses would otherwise be lost along
  // with it, and fixing a typo should not mean retyping the rest. It carries
  // the branch choice separately from its text because "other, with nothing
  // typed" is a draft worth reopening too.
  const DEV_BRANCH_OTHER = "other"; // never sent: the text box's value is
  function openWorkspaceSettings(w, draft) {
    const d = draft || {
      other: !!w.dev_branch, branch: w.dev_branch || "",
      remote: w.sync_remote || "",
      idle: w.idle_agents === "park" ? "park" : "leave",
      startDir: w.start_dir || "",
      envText: envText(w.env),
    };
    const name = w.name || w.id;
    dialogFields({
      title: "settings — " + name,
      submitLabel: "save",
      hint: "enter saves (⌘/ctrl+enter in the env box) · esc cancels · the start directory and env apply to panes started after saving",
      fields: [
        {
          label: "development branch — the sync dot compares it with its remote",
          value: d.other ? DEV_BRANCH_OTHER : "",
          choices: [
            { value: "", label: "master / main (automatic)" },
            { value: DEV_BRANCH_OTHER, label: "other" },
          ],
          onChange: (v, rows) => {
            // rows[1] is the branch box; its .field wrapper carries the label.
            const box = rows[1].input;
            const show = v === DEV_BRANCH_OTHER;
            box.parentElement.style.display = show ? "" : "none";
            // Choosing "other" is choosing to type a name, so the caret goes
            // there. On open this is harmless: dialogFields focuses the first
            // field after the onChange pass.
            if (show && document.activeElement === rows[0].input) box.focus();
          },
        },
        { label: "branch name", value: d.branch, placeholder: "e.g. develop, trunk, release/2.0" },
        { label: "sync remote", value: d.remote, placeholder: "automatic: the branch's own remote, else origin (upstream for a fork)" },
        {
          label: "idle agents on clean / sleep",
          value: d.idle,
          choices: [
            { value: "leave", label: "leave them running" },
            { value: "park", label: "park them — resume on wake" },
          ],
        },
        { label: "new tabs open in", value: d.startDir, placeholder: "beside the current tab — or e.g. web, ../shared, /srv/app" },
        { label: "env for new panes", value: d.envText, rows: 3, placeholder: "KEY=VALUE, one per line — not for secrets" },
      ],
      onSubmit: (choice, typed, remote, idle, startDir, envTextValue) => {
        const next = { other: choice === DEV_BRANCH_OTHER, branch: typed, remote, idle, startDir, envText: envTextValue };
        const patch = wsSettingsPatch(w, next);
        if (patch.error) {
          toast("settings: " + patch.error, { ms: FAIL_TOAST_MS });
          openWorkspaceSettings(w, next);
          return;
        }
        if (!patch.changes.length) { toast(name + ": settings unchanged"); return; }
        sendCmdAwait("workspace.settings", patch.params, (res) => {
          if (!res.ok) {
            toast("settings: " + (res.error || "unknown"), { ms: FAIL_TOAST_MS });
            openWorkspaceSettings(w, next);
            return;
          }
          toast(name + " — " + patch.changes.join(" · "));
        });
      },
    });
  }

  // wsSettingsPatch turns what the settings dialog holds (d, the draft shape)
  // into a workspace.settings patch for workspace w: only the settings that
  // differ from w's current values. Returns {params, changes} — changes being
  // the phrases the success toast lists — or {error} for the mistakes only the
  // dialog can make. Every other check is the server's (workspace.Normalize*),
  // so the dialog and `catctl set-ws` refuse the same values in the same words.
  //
  // Each stored value is compared in its stored form: "" for the defaults, and
  // "" rather than "leave" for idle agents. The env is only parsed when its
  // text differs from what the dialog opened on, so a box nobody touched can
  // never be re-sent because of how a value happened to round-trip.
  function wsSettingsPatch(w, d) {
    const params = { id: w.id };
    const changes = [];
    // The one case only the dialog can produce: "other" with nothing written,
    // which would otherwise quietly mean "automatic" and save the opposite of
    // what was picked.
    const branch = d.other ? d.branch.trim() : "";
    if (d.other && !branch) return { error: "enter a branch name, or pick master / main" };
    if (branch !== (w.dev_branch || "")) {
      params.dev_branch = branch;
      changes.push("development branch " + (branch || "master / main"));
    }
    const remote = d.remote.trim();
    if (remote !== (w.sync_remote || "")) {
      params.sync_remote = remote;
      changes.push("sync remote " + (remote || "automatic"));
    }
    const idle = d.idle === "park" ? "park" : "leave";
    if ((idle === "park" ? "park" : "") !== (w.idle_agents || "")) {
      params.idle_agents = idle;
      changes.push("idle agents: " + idle);
    }
    const dir = d.startDir.trim();
    if (dir !== (w.start_dir || "")) {
      params.start_dir = dir;
      changes.push("new tabs open " + (dir ? "in " + dir : "beside the current tab"));
    }
    if (d.envText !== envText(w.env)) {
      const parsed = parseEnvText(d.envText);
      if (parsed.error) return { error: parsed.error };
      if (!sameEnv(parsed.env, w.env)) {
        // The whole set, {} included: workspace.settings replaces the env
        // rather than merging it, so a removed line is a removed variable.
        params.env = parsed.env;
        const n = Object.keys(parsed.env).length;
        changes.push(n ? "env: " + n + (n === 1 ? " variable" : " variables") : "no env");
      }
    }
    return { params, changes };
  }

  // envText renders a workspace's env as the dialog edits it: one KEY=VALUE per
  // line, sorted, since a map has no order of its own and the box should read
  // the same every time it opens.
  function envText(env) {
    return Object.keys(env || {}).sort().map((k) => k + "=" + env[k]).join("\n");
  }

  // parseEnvText is envText's inverse: {env} for text that parses, {error}
  // naming the first line that does not. Blank lines are skipped and each line
  // is trimmed; the name is everything before the first "=", the value
  // everything after it, so a value may hold "=" itself. Only the shape is
  // checked — whether a name is allowed is the server's call.
  function parseEnvText(text) {
    const env = {};
    const lines = (text || "").split("\n");
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i].trim();
      if (!line) continue;
      const at = line.indexOf("=");
      if (at <= 0) return { error: "env line " + (i + 1) + " is not KEY=VALUE: " + line };
      const k = line.slice(0, at).trim();
      if (Object.prototype.hasOwnProperty.call(env, k)) return { error: "env sets " + k + " twice" };
      env[k] = line.slice(at + 1);
    }
    return { env };
  }

  // sameEnv reports whether two env maps hold the same variables; a missing
  // map is an empty one.
  function sameEnv(a, b) {
    const ka = Object.keys(a || {}), kb = Object.keys(b || {});
    return ka.length === kb.length && ka.every((k) => Object.prototype.hasOwnProperty.call(b, k) && b[k] === a[k]);
  }

  function confirmCloseWorkspace(w) {
    dialogConfirm({
      title: "close workspace",
      message: "Close workspace “" + w.name + "” (" + w.id + ")? All of its tabs and panes will be closed.",
      confirmLabel: "close workspace", danger: true,
      onConfirm: () => sendCmd("workspace.close", { id: w.id }),
    });
  }
  function confirmStopServer() {
    dialogConfirm({
      title: "stop server",
      message: "Stop the cats server? Session state is saved and the persistent cathost daemon keeps your shells alive, but every browser disconnects.",
      confirmLabel: "stop server", danger: true,
      onConfirm: () => sendCmd("server.stop", {}),
    });
  }

