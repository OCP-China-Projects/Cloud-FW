// Copyright 2014-2019 the u-root Authors. All rights reserved
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package libinit

import (
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	
	"golang.org/x/sys/unix"
)

// WaitOrphans waits for all remaining processes on the system to exit.
func WaitOrphans() uint {
	var numReaped uint
	for {
		var (
			s unix.WaitStatus
			r unix.Rusage
		)
		p, err := unix.Wait4(-1, &s, 0, &r)
		if p == -1 {
			break
		}
		log.Printf("%v: exited with %v, status %v, rusage %v", p, err, s, r)
		numReaped++
	}
	return numReaped
}

// WithTTYControl turns on controlling the TTY on this command.
func WithTTYControl(ctty bool) CommandModifier {
	return func(c *exec.Cmd) {
		if c.SysProcAttr == nil {
			c.SysProcAttr = &unix.SysProcAttr{}
		}
		c.SysProcAttr.Setctty = ctty
		c.SysProcAttr.Setsid = ctty
	}
}

func WithMultiTTY(mtty bool, openFn func([]string) ([]io.Writer, error), ttyNames []string) CommandModifier {
	return func(c *exec.Cmd) {
		if mtty {
			ww, err := openFn(ttyNames)
			if err != nil {
				log.Printf("%q: open devices for multi-TTY output: %v", c.Path, err)
				log.Printf("falling back to default stdout and stderr")
				return
			}

			// If no TTYs are available, just return.
			if len(ww) == 0 {
				return
			}

			// Keep stdin, stdout, and stderr on a real TTY.
			// Passing io.MultiWriter to exec.Cmd causes the child's stdout/stderr to be pipes,
			// which breaks interactive applications (like shells, bubbline, etc.) that expect
			// a real terminal to configure terminal attributes.
			if f, ok := ww[0].(*os.File); ok {
				c.Stdin = f
				c.Stdout = f
				c.Stderr = f
				return
			}


			c.Stdout = io.MultiWriter(ww...)
			c.Stderr = io.MultiWriter(ww...)
		}
	}
}

// WithCloneFlags adds clone(2) flags to the *exec.Cmd.
func WithCloneFlags(flags uintptr) CommandModifier {
	return func(c *exec.Cmd) {
		if c.SysProcAttr == nil {
			c.SysProcAttr = &unix.SysProcAttr{}
		}
		c.SysProcAttr.Cloneflags = flags
	}
}

func init() {
	osDefault = linuxDefault
}

func linuxDefault(c *exec.Cmd) {
	c.SysProcAttr = &unix.SysProcAttr{
		Setctty: true,
		Setsid:  true,
	}
}

// normalizeCommandPath walks the symlink chain for cmd.Path and sets args[0]
// to the correct bb-mode applet name (the last symlink before the real binary).
//
// Example chain: /bin/defaultsh → /bbin/gosh → /bbin/bb (real binary)
//   - cmd.Path  = /bbin/bb  (the real executable)
//   - args[0]   = "gosh"    (the applet name bb dispatches on)
func normalizeCommandPath(cmd *exec.Cmd) {
	current := cmd.Path
	prev := current
	for i := 0; i < 10; i++ { // limit hops to prevent infinite loops
		target, err := os.Readlink(current)
		if err != nil {
			break // current is the real file (not a symlink)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(current), target)
		}
		target = filepath.Clean(target)
		prev = current
		current = target
	}
	if prev == cmd.Path && current == cmd.Path {
		return // not a symlink at all
	}
	cmd.Path = current
	if len(cmd.Args) > 0 {
		cmd.Args[0] = filepath.Base(prev)
	}
}


// FIX ME: make it not linux-specific
// RunCommands runs commands in sequence.
//
// RunCommands returns how many commands existed and were attempted to run.
//
// commands must refer to absolute paths at the moment.
func RunCommands(debug func(string, ...any), commands ...*exec.Cmd) int {
	var cmdCount int
	for _, cmd := range commands {
		normalizeCommandPath(cmd)
		if _, err := os.Stat(cmd.Path); os.IsNotExist(err) {
			debug("%v", err)
			continue
		}

		cmdCount++
		debug("Trying to run %v", cmd)
		if err := cmd.Start(); err != nil {
			log.Printf("Error starting %v: %v", cmd, err)
			continue
		}

		for {
			var s unix.WaitStatus
			var r unix.Rusage
			if p, err := unix.Wait4(-1, &s, 0, &r); p == cmd.Process.Pid {
				debug("Shell exited, exit status %d", s.ExitStatus())
				break
			} else if p != -1 {
				debug("Reaped PID %d, exit status %d", p, s.ExitStatus())
			} else {
				debug("Error from Wait4 for orphaned child: %v", err)
				break
			}
		}
		if err := cmd.Process.Release(); err != nil {
			log.Printf("Error releasing process %v: %v", cmd, err)
		}
	}
	return cmdCount
}
