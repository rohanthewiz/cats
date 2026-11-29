//go:build ghostty

package main

import (
	"context"
	"time"

	"github.com/rohanthewiz/cats/internal/app"
	"github.com/rohanthewiz/cats/internal/gitclone"
)

// cloneTimeout bounds a workspace.create clone. Generous, because a large
// repository over a slow link is a legitimate ten minutes — but finite, so a
// remote that accepts the connection and then says nothing cannot leave the
// command (and the toast waiting on it) open forever.
const cloneTimeout = 15 * time.Minute

// StartWorkspaceClone is workspace.create for a repository that is not on disk
// yet (app.Backend seam): clone, then open a workspace on the checkout.
func (o *orch) StartWorkspaceClone(r app.Responder, c app.WorkspaceClone) {
	o.startWorkspaceClone(nil, r, c)
}

// startWorkspaceClone is StartWorkspaceClone with the issuing window carried
// through, so the new workspace opens in the window that asked for it — see
// startWorktreeCreate. Loop-goroutine only.
//
// The clone runs in this process rather than through a cathost (where the
// worktree commands go): the dispatcher only sends a clone for a local
// workspace, and git here is the same git a local cathost would run.
//
// Nothing in the model changes until the clone has landed. A workspace created
// up front would be rooted on a directory that does not exist yet — its first
// pane would fall back somewhere else — and a failed clone would leave it
// behind to be cleaned up by hand.
//
// A destination that is already a checkout of this repository is opened as it
// is, with no clone (Reused in the result). The request is "a workspace on
// this project", and the project is already where it would have landed: a
// clone made earlier, or a repository created in that folder and pushed —
// which is how a new repo usually reaches GitHub. Failing it with "already
// exists" left the user looking at the very folder they asked for and an
// unchanged workspace list. Any other existing destination still fails in
// Clone, so a workspace is never opened on a folder that only shares a name
// with the repository.
//
//	dest missing / empty ─────────────────────► git clone ─► open workspace
//	dest = checkout whose origin is req.URL ──► (no git) ──► open workspace (reused)
//	dest = anything else ─────────────────────► fail "already exists: <dest>"
func (o *orch) startWorkspaceClone(c *client, r app.Responder, req app.WorkspaceClone) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), cloneTimeout)
		defer cancel()
		// Checked here, off the loop goroutine, because it shells out to git.
		reused := gitclone.CheckoutOf(ctx, req.Dest, req.URL)
		var err error
		if !reused {
			err = gitclone.Clone(ctx, req.URL, req.Dest)
		}
		o.post(func() {
			if err != nil {
				r.Fail(err.Error())
				return
			}
			id, err := o.session.CreateWorkspaceAtOn(req.Dest, req.Host)
			if err != nil {
				verb := "cloned into "
				if reused {
					verb = "found a checkout at "
				}
				r.Fail(verb + req.Dest + ", but opening a workspace failed: " + err.Error())
				return
			}
			if req.Name != "" {
				_ = o.session.RenameWorkspace(id, req.Name)
			}
			o.setViewWorkspace(c, id)
			o.applyModel()
			r.OK(app.WorkspaceCreateResult{ID: id, Reused: reused})
		})
	}()
}
