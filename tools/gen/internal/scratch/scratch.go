// Package scratch makes throwaway copies of the repository for the
// generator's end-to-end checks (tools/gen/roundtrip, tools/gen/testgen
// and the resource package's tests), and runs commands in them.
package scratch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Root returns the repository root: the nearest ancestor of the working
// directory that holds tools/tools.mod.
func Root() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "tools", "tools.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("repository root (tools/tools.mod) not found above the working directory")
		}
		dir = parent
	}
}

// Files lists the files of the working tree as git sees them: tracked and
// untracked-but-not-ignored (so .env, dist/, node_modules/ are left out).
func Files(root string) ([]string, error) {
	cmd := exec.CommandContext(context.Background(), "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var files []string
	seen := map[string]bool{}
	for f := range strings.SplitSeq(strings.TrimRight(string(out), "\x00"), "\x00") {
		// An unmerged path (mid-merge, mid-cherry-pick) is listed once per
		// index stage.
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		if _, err := os.Lstat(filepath.Join(root, f)); err != nil {
			continue // deleted in the working tree
		}
		files = append(files, f)
	}
	return files, nil
}

// Copy copies the working tree of root (see Files) into dst.
func Copy(root, dst string) error {
	files, err := Files(root)
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := copyFile(filepath.Join(root, f), filepath.Join(dst, f)); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// Run runs a command in dir, streaming its output to w (with a prefix per
// line when prefix is not empty). env is the complete environment; nil
// means the current one. Cancelling ctx kills the command.
func Run(ctx context.Context, w io.Writer, prefix, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	pw := &prefixWriter{w: w, prefix: prefix}
	cmd.Stdout, cmd.Stderr = pw, pw
	_, _ = fmt.Fprintf(w, "%s$ %s\n", prefix, strings.Join(append([]string{name}, args...), " "))
	err := cmd.Run()
	pw.flush()
	if err != nil {
		return fmt.Errorf("%s %s (in %s): %w", name, strings.Join(args, " "), dir, err)
	}
	return nil
}

type prefixWriter struct {
	w      io.Writer
	prefix string
	buf    bytes.Buffer
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.buf.Write(b)
	for {
		i := bytes.IndexByte(p.buf.Bytes(), '\n')
		if i < 0 {
			return len(b), nil // incomplete line: keep it
		}
		_, _ = fmt.Fprintf(p.w, "%s%s", p.prefix, p.buf.Next(i+1))
	}
}

func (p *prefixWriter) flush() {
	if p.buf.Len() > 0 {
		_, _ = fmt.Fprintf(p.w, "%s%s\n", p.prefix, p.buf.String())
		p.buf.Reset()
	}
}

// FreePort returns a TCP port that was free a moment ago on localhost.
func FreePort(ctx context.Context) (int, error) {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
