package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Concurrency safety for the on-disk state (config.json, token-cache.json,
// pending-login.json). Two CLI processes may touch the same account at once —
// an agent refreshing a token while a human runs `auth login`, for example —
// so every read-modify-write cycle runs under an exclusive lock and every
// file is replaced atomically. A partially written config file would drop
// credentials on the floor, which is exactly the failure mode SEC-SPEC §4
// forbids.
//
// Each file gets its OWN lock, and the locks are always taken in the order
// config -> token cache, so no cycle can form: a mutation of the
// configuration may clear a cached token (config lock held, token lock taken
// second) but never the other way round.

// lockTimeout bounds how long a writer waits for the lock before giving up.
// The critical sections are a few hundred microseconds (read + JSON encode +
// rename), so a multi-second budget is generous.
const lockTimeout = 5 * time.Second

// lockRetryDelay is the pause between lock acquisition attempts.
const lockRetryDelay = 20 * time.Millisecond

// configLockFile guards the configuration file.
const configLockFile = "config.lock"

// tokenLockFile guards the access-token cache.
const tokenLockFile = "token-cache.lock"

// lockPath returns the path of a named lock file.
func lockPath(name string) string {
	return filepath.Join(Dir(), name)
}

// withFileLock runs fn while holding the named exclusive lock. The lock is a
// create-exclusive marker file: the winner creates it, the others poll until
// it disappears. A stale lock (left behind by a killed process) is broken
// once it is older than lockTimeout so a crashed run cannot wedge the CLI
// forever.
//
// withFileLock must not be nested for the SAME lock file: every helper that
// takes a lock writes a single file and never calls another helper that
// takes the same lock.
func withFileLock(name string, fn func() error) error {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	path := lockPath(name)
	deadline := time.Now().Add(lockTimeout)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			defer func() { _ = os.Remove(path) }()
			return fn()
		}
		if !os.IsExist(err) {
			return fmt.Errorf("acquiring state lock: %w", err)
		}
		if time.Now().After(deadline) {
			// The holder has had longer than the whole critical section
			// budget: treat the marker as stale and take it over.
			if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > lockTimeout {
				_ = os.Remove(path)
				deadline = time.Now().Add(lockTimeout)
				continue
			}
			return fmt.Errorf("acquiring state lock: timed out after %s (remove %s if no other wechat-mp-cli process is running)", lockTimeout, path)
		}
		time.Sleep(lockRetryDelay)
	}
}

// writeFileAtomic replaces path with data via a same-directory temp file and
// a rename, so a reader never observes a half-written file and a crash never
// leaves a truncated config behind.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("creating temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("setting permissions on %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("flushing %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}
