//go:build darwin

package detect

/*
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <libproc.h>
#include <sys/sysctl.h>

static int fg_pgrp(int fd) {
    return (int)tcgetpgrp(fd);
}

// list_pgrp_pids fills pids[] with the pids in process group pgid; returns count.
static int list_pgrp_pids(uint32_t pgid, int *pids, int maxpids) {
    int n = proc_listpids(PROC_PGRP_ONLY, pgid, pids, maxpids * (int)sizeof(int));
    if (n <= 0) return 0;
    return n / (int)sizeof(int);
}

static int proc_comm(int pid, char *buf, int size) {
    return proc_name(pid, buf, (uint32_t)size);
}

static int proc_path(int pid, char *buf, int size) {
    return proc_pidpath(pid, buf, (uint32_t)size);
}

// proc_cwd copies pid's current working directory into buf; returns its length
// (0 on failure — a dead pid, or a path that does not fit).
static int proc_cwd(int pid, char *buf, int size) {
    struct proc_vnodepathinfo vpi;
    if (proc_pidinfo(pid, PROC_PIDVNODEPATHINFO, 0, &vpi, sizeof(vpi)) <= 0) return 0;
    size_t len = strlen(vpi.pvi_cdir.vip_path);
    if (len == 0 || (int)len >= size) return 0;
    memcpy(buf, vpi.pvi_cdir.vip_path, len + 1);
    return (int)len;
}

// proc_vnode_fds fills out[] with pid's open descriptors that are vnodes —
// files and directories, as opposed to sockets, pipes and kqueues — and returns
// how many it wrote (0 on failure: a dead pid, or one this process may not
// inspect).
//
// PROC_PIDLISTFDS is asked twice: once with no buffer, which answers with the
// byte size the table needs, then for the table itself. A descriptor opened
// between the two is simply not seen; the caller re-reads on a cadence, so the
// next read sees it.
static int proc_vnode_fds(int pid, int *out, int max) {
    int size = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, NULL, 0);
    if (size <= 0) return 0;
    struct proc_fdinfo *fds = malloc((size_t)size);
    if (fds == NULL) return 0;
    int n = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, size);
    int k = 0;
    if (n > 0) {
        int count = n / (int)sizeof(struct proc_fdinfo);
        for (int i = 0; i < count && k < max; i++) {
            if (fds[i].proc_fdtype == PROX_FDTYPE_VNODE) out[k++] = fds[i].proc_fd;
        }
    }
    free(fds);
    return k;
}

// proc_fd_path copies the path of pid's vnode descriptor fd into buf; returns
// its length (0 on failure: the descriptor closed since it was listed, or a
// path that does not fit).
static int proc_fd_path(int pid, int fd, char *buf, int size) {
    struct vnode_fdinfowithpath vi;
    if (proc_pidfdinfo(pid, fd, PROC_PIDFDVNODEPATHINFO, &vi, PROC_PIDFDVNODEPATHINFO_SIZE) != PROC_PIDFDVNODEPATHINFO_SIZE) return 0;
    size_t len = strlen(vi.pvip.vip_path);
    if (len == 0 || (int)len >= size) return 0;
    memcpy(buf, vi.pvip.vip_path, len + 1);
    return (int)len;
}

// proc_args fetches KERN_PROCARGS2 for pid into buf; returns bytes written (0 on failure).
static int proc_args(int pid, char *buf, int size) {
    int mib[3] = { CTL_KERN, KERN_PROCARGS2, pid };
    size_t len = (size_t)size;
    if (sysctl(mib, 3, buf, &len, NULL, 0) != 0) return 0;
    return (int)len;
}
*/
import "C"

import "unsafe"

const (
	maxGroupPids = 256
	pathBufSize  = 4096
	argsBufSize  = 1 << 16
	// maxOpenFiles bounds ProcessOpenFiles' descriptor table. An agent holds a
	// few hundred at most; past this many the answer is truncated rather than
	// allocated without bound for a process that leaks descriptors.
	maxOpenFiles = 4096
)

// ForegroundPGID returns the foreground process-group id of the terminal whose
// master fd is fd, or -1 if there is none. This is the cheap probe (a single
// tcgetpgrp) the detector uses to gate the far more expensive ForegroundAgent
// enumeration — see internal/orchestration/detectthrottle.go.
func ForegroundPGID(fd uintptr) int {
	pgid := int(C.fg_pgrp(C.int(fd)))
	if pgid <= 0 {
		return -1
	}
	return pgid
}

// ForegroundAgent returns the canonical agent label for the foreground process
// group of the terminal whose master fd is fd, or "" for a plain shell /
// unidentified program. Prefers the process-group leader, then any member.
func ForegroundAgent(fd uintptr) string {
	agent, _ := ForegroundAgentPIDs(fd)
	return agent
}

// ForegroundAgentPIDs is ForegroundAgent plus every pid in the group that
// identified as that agent, leader first. nil whenever the label is "".
//
// The pids are what turn "this pane runs claude" into "this pane runs *that*
// conversation": an agent keeps a registry of its live processes keyed by pid
// (AgentSessionID), and a pid is the only handle on it a terminal has. Without
// one, two panes running the same agent in the same directory are
// indistinguishable from the outside, and anything keyed on the directory alone
// answers both with whichever session wrote last.
//
// All of them rather than one, because the process that carries the *name* need
// not be the one that keeps the state: a shim or wrapper script called claude is
// what argv identifies, while the registry entry belongs to the real binary it
// exec'd or forked. The caller tries them in order and takes the first that
// answers.
func ForegroundAgentPIDs(fd uintptr) (string, []int) {
	pgid := int(C.fg_pgrp(C.int(fd)))
	if pgid <= 0 {
		return "", nil
	}
	pids := make([]C.int, maxGroupPids)
	n := int(C.list_pgrp_pids(C.uint32_t(pgid), &pids[0], C.int(maxGroupPids)))
	if n <= 0 {
		// Enumeration failed: the leader is the only pid we still hold.
		if label := identifyPid(pgid); label != "" {
			return label, []int{pgid}
		}
		return "", nil
	}
	var agent string
	var matched []int
	for i := 0; i < n && i < maxGroupPids; i++ {
		pid := int(pids[i])
		if pid == 0 {
			continue
		}
		label := identifyPid(pid)
		if label == "" {
			continue
		}
		if pid == pgid {
			// The leader's label wins outright, and its pid leads the list.
			agent = label
			matched = append([]int{pid}, matched...)
			continue
		}
		if agent == "" {
			agent = label
		}
		matched = append(matched, pid)
	}
	return agent, matched
}

// ProcessCwd returns pid's current working directory, or "" when it cannot be
// read (a pid that has exited, or one this process may not inspect). Callers
// pass the pane's own PTY child — the shell whose `cd` moves the directory —
// because the terminal itself reports one only if the shell emits OSC 7, which
// most default shell setups do not.
func ProcessCwd(pid int) string {
	if pid <= 0 {
		return ""
	}
	buf := make([]C.char, pathBufSize)
	if n := C.proc_cwd(C.int(pid), &buf[0], C.int(len(buf))); n <= 0 {
		return ""
	}
	return C.GoString(&buf[0])
}

// ProcessExe returns the absolute path of the executable pid is running, or ""
// when it cannot be read. proc_pidpath reports the vnode the kernel actually
// exec'd, so symlinks along the way (a ~/.cats/bin link, a dev-linked plugin
// dir) are already resolved — which is what lets the orchestrator recognise a
// plugin binary by where it lives rather than by what it was called.
func ProcessExe(pid int) string {
	if pid <= 0 {
		return ""
	}
	return procPath(pid)
}

// ProcessArgs returns pid's argv as the kernel recorded it at exec, or nil
// when it cannot be read. It complements ProcessExe for a job that is a
// script: the kernel runs a `#!` file by exec'ing its interpreter with the
// script's path spliced in as an argument, so the executable is /bin/sh (or
// python, …) and only argv says which file it is running. KERN_PROCARGS2
// holds the argv the process was started with; a program that rewrites its
// own argv later is not reflected, which is fine for naming a script.
func ProcessArgs(pid int) []string {
	if pid <= 0 {
		return nil
	}
	return procArgv(pid)
}

// ProcessOpenFiles returns the paths of the files and directories pid holds
// open, nil when they cannot be read (a pid that has exited, or one this process
// may not inspect — another user's, without root). Paths are as the kernel
// resolved them, so a symlink along the way (/var → /private/var) is already
// followed.
//
// It exists for agents that keep no pid-keyed registry but do hold a per-
// conversation file open for as long as they are in that conversation (see
// agySession): the open descriptor *is* the registry entry. It is the libproc
// equivalent of `lsof -p pid`, without the fork and exec: one call for the
// descriptor table, then one per vnode descriptor for its path, a few hundred
// syscalls for a busy agent.
func ProcessOpenFiles(pid int) []string {
	if pid <= 0 {
		return nil
	}
	fds := make([]C.int, maxOpenFiles)
	n := int(C.proc_vnode_fds(C.int(pid), &fds[0], C.int(maxOpenFiles)))
	if n <= 0 {
		return nil
	}
	// One path buffer for every descriptor: proc_fd_path copies into it and
	// C.GoString copies out, so nothing is kept between iterations.
	buf := make([]C.char, pathBufSize)
	paths := make([]string, 0, n)
	for i := 0; i < n; i++ {
		if C.proc_fd_path(C.int(pid), fds[i], &buf[0], C.int(len(buf))) > 0 {
			paths = append(paths, C.GoString(&buf[0]))
		}
	}
	return paths
}

// identifyPid checks a process's comm, exec-path basename, and argv for an agent.
func identifyPid(pid int) string {
	cands := make([]string, 0, 8)
	if s := procComm(pid); s != "" {
		cands = append(cands, s)
	}
	if s := procPath(pid); s != "" {
		cands = append(cands, s)
	}
	cands = append(cands, procArgv(pid)...)
	return IdentifyFirst(cands...)
}

func procComm(pid int) string {
	buf := make([]C.char, pathBufSize)
	if n := C.proc_comm(C.int(pid), &buf[0], C.int(len(buf))); n <= 0 {
		return ""
	}
	return C.GoString(&buf[0])
}

func procPath(pid int) string {
	buf := make([]C.char, pathBufSize)
	if n := C.proc_path(C.int(pid), &buf[0], C.int(len(buf))); n <= 0 {
		return ""
	}
	return C.GoString(&buf[0])
}

// procArgv parses KERN_PROCARGS2: [int32 argc][exec_path\0][padding\0..][argv0\0 argv1\0 ...].
func procArgv(pid int) []string {
	buf := make([]C.char, argsBufSize)
	n := int(C.proc_args(C.int(pid), &buf[0], C.int(argsBufSize)))
	if n < 4 {
		return nil
	}
	raw := C.GoBytes(unsafe.Pointer(&buf[0]), C.int(n))
	argc := int(int32(uint32(raw[0]) | uint32(raw[1])<<8 | uint32(raw[2])<<16 | uint32(raw[3])<<24))
	if argc <= 0 {
		return nil
	}
	p := 4
	for p < len(raw) && raw[p] != 0 { // skip exec_path
		p++
	}
	for p < len(raw) && raw[p] == 0 { // skip null padding
		p++
	}
	args := make([]string, 0, argc)
	for p < len(raw) && len(args) < argc {
		start := p
		for p < len(raw) && raw[p] != 0 {
			p++
		}
		args = append(args, string(raw[start:p]))
		p++ // skip terminating null
	}
	return args
}
