package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed Makefile.aak
var backendRules []byte

var backendID = fmt.Sprintf("%x", sha256.Sum256(backendRules))

//go:embed example/.gitignore example/aak.toml example/src/main.act example/tests/main_test.act example/tests/main_prs_test.act
var templates embed.FS

func releaseBackend() (string, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "aak", "backend", backendID)
	if !makePath.MatchString(dir) {
		return "", fmt.Errorf("unsupported cache path %q; set XDG_CACHE_HOME to a supported absolute path", dir)
	}
	file := filepath.Join(dir, "Makefile.aak")
	if data, err := os.ReadFile(file); err == nil {
		return verifyBackend(file, data)
	} else if !os.IsNotExist(err) {
		return "", err
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(dir, ".rules-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(backendRules)
	closeErr := temp.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	// Concurrent first runs publish complete bytes without replacing an
	// existing file or changing its mtime for Make's dependency checks.
	if err := os.Link(temp.Name(), file); err == nil {
		return file, nil
	} else if !os.IsExist(err) {
		return "", err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return verifyBackend(file, data)
}

func verifyBackend(file string, data []byte) (string, error) {
	if !bytes.Equal(backendRules, data) {
		return "", fmt.Errorf("cached rules at %q do not match the embedded rules", file)
	}
	return file, nil
}

func initProject(project string) (err error) {
	files := []string{".gitignore", "aak.toml", "src/main.act", "tests/main_test.act", "tests/main_prs_test.act"}
	var missingDirs []string
	for _, subdir := range []string{"src", "tests"} {
		dir := filepath.Join(project, subdir)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			missingDirs = append(missingDirs, dir)
		} else if err != nil {
			return err
		} else if !info.IsDir() {
			return fmt.Errorf("template directory %q must be a real directory", dir)
		}
	}
	for _, name := range files {
		dest := filepath.Join(project, name)
		if _, err := os.Lstat(dest); err == nil {
			return fmt.Errorf("template file already exists: %s", dest)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	for _, dir := range missingDirs {
		if err := os.Mkdir(dir, 0755); err != nil {
			return err
		}
	}

	var created []string
	defer func() {
		if err != nil {
			for _, file := range created {
				os.Remove(file)
			}
		}
	}()
	for _, name := range files {
		data, err := templates.ReadFile("example/" + name)
		if err != nil {
			return err
		}
		dest := filepath.Join(project, name)
		file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		created = append(created, dest)
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
