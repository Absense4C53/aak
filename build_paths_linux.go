package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Absense4C53/aak/internal/config"
)

const tomlBuildDir = "aak-toml"
const tomlLockDir = ".aak-locks"

type buildScope struct{ design, profile string }

func (s buildScope) validate() error {
	if s.design == "" && s.profile != "" {
		return errors.New("clean requires --design when specifying --profile")
	}
	if s.design != "" && !config.ValidObjectName(s.design) {
		return fmt.Errorf("invalid design name %q", s.design)
	}
	if s.profile != "" && !config.ValidObjectName(s.profile) {
		return fmt.Errorf("invalid profile name %q", s.profile)
	}
	return nil
}

func (s buildScope) components() []string {
	parts := []string{"build", tomlBuildDir}
	if s.design != "" {
		parts = append(parts, s.design)
	}
	if s.profile != "" {
		parts = append(parts, s.profile)
	}
	return parts
}

const dirFlags = syscall.O_RDONLY | syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_DIRECTORY

func openProjectRoot(project string) (*os.File, error) {
	fd, err := syscall.Open(project, dirFlags, 0)
	if err != nil {
		return nil, fmt.Errorf("open project directory: %w", err)
	}
	return os.NewFile(uintptr(fd), project), nil
}

// Walk one component at a time from a pinned directory. Neither opening a
// component nor creating a missing one follows symlinks in the build tree.
func openBuildDirectory(root *os.File, parts []string, create bool) (*os.File, error) {
	dir := root
	for _, part := range parts {
		name := filepath.Join(dir.Name(), part)
		fd, err := syscall.Openat(int(dir.Fd()), part, dirFlags, 0)
		if errors.Is(err, syscall.ENOENT) && create {
			err = syscall.Mkdirat(int(dir.Fd()), part, 0755)
			if err == nil || errors.Is(err, syscall.EEXIST) {
				fd, err = syscall.Openat(int(dir.Fd()), part, dirFlags, 0)
			}
		}
		if dir != root {
			dir.Close()
		}
		if err != nil {
			if errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) {
				return nil, fmt.Errorf("build or lock path %q must be a real directory", name)
			}
			return nil, fmt.Errorf("open directory %q: %w", name, err)
		}
		dir = os.NewFile(uintptr(fd), name)
	}
	return dir, nil
}

func lockProject(ctx context.Context, root *os.File, mode int) (*os.File, error) {
	dir, err := openBuildDirectory(root, []string{tomlLockDir}, true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return lockBuildFile(ctx, dir, "project.lock", mode)
}

// The caller already holds the project lock. Keep combination lock files
// outside the product tree so cleanup never changes the inode used by flock.
func lockBuildCombination(ctx context.Context, root *os.File, s buildScope) (*os.File, error) {
	dir, err := openBuildDirectory(root, []string{tomlLockDir, "combinations", s.design}, true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return lockBuildFile(ctx, dir, s.profile, syscall.LOCK_EX)
}

func prepareBuildCombination(ctx context.Context, root *os.File, scope buildScope) (*os.File, error) {
	lock, err := lockBuildCombination(ctx, root, scope)
	if err != nil {
		return nil, err
	}
	output, err := openBuildDirectory(root, scope.components(), true)
	if err != nil {
		lock.Close()
		return nil, err
	}
	output.Close()
	return lock, nil
}

func lockBuildFile(ctx context.Context, dir *os.File, name string, mode int) (*os.File, error) {
	path := filepath.Join(dir.Name(), name)
	flags := syscall.O_RDWR | syscall.O_CREAT | syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	fd, err := syscall.Openat(int(dir.Fd()), name, flags, 0600)
	if err != nil {
		return nil, fmt.Errorf("open lock %q: %w", path, err)
	}
	lock := os.NewFile(uintptr(fd), path)
	if err := waitBuildLock(ctx, fd, mode); err != nil {
		lock.Close()
		return nil, fmt.Errorf("acquire lock %q: %w", path, err)
	}
	return lock, nil
}

func waitBuildLock(ctx context.Context, fd, mode int) error {
	var info syscall.Stat_t
	if err := syscall.Fstat(fd, &info); err != nil {
		return err
	}
	if info.Mode&syscall.S_IFMT != syscall.S_IFREG || info.Nlink != 1 {
		return errors.New("lock must be a regular file with one link")
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := syscall.Flock(fd, mode|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			return err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func cleanTOML(ctx context.Context, project string, s buildScope, stdout, stderr io.Writer) error {
	root, err := openProjectRoot(project)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockProject(ctx, root, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()

	parts := s.components()
	name := parts[len(parts)-1]
	parent, err := openBuildDirectory(root, parts[:len(parts)-1], false)
	if errors.Is(err, syscall.ENOENT) {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	target, err := openBuildDirectory(parent, []string{name}, false)
	if errors.Is(err, syscall.ENOENT) {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	target.Close()

	// Anchor removal at the checked parent. rm removes links in the tree
	// without following them and refuses to descend onto other filesystems.
	cmd := exec.Command("rm", "-rf", "--one-file-system", "--preserve-root=all", "--", "/proc/self/fd/3/"+name)
	cmd.Dir = project
	cmd.ExtraFiles = []*os.File{parent, lock}
	return supervise(ctx, cmd, stdout, stderr, true)
}
