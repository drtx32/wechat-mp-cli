package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
//
// A persistent guard file is locked by the OS for the entire critical section,
// including every check, creation, or recovery of the legacy marker. Never
// rename or remove the guard: all contenders must lock the same file. The OS
// releases it when a process exits, even when defers do not run. Keep the
// marker protocol so existing state directories and older CLIs can still
// recognize a live holder.
//
// The create-exclusive marker file carries its owner's pid and
// a unique token. While the owner holds the lock it refreshes the file's
// timestamp every lockHeartbeatInterval, so the timestamp answers "is the
// owner still there?" and not "when did the owner start?". Elapsed time
// alone cannot say that: `config.Update` holds the lock across keyring
// reads and writes, and the macOS keychain backend can wait for a human
// authorization for minutes. A waiter that reclaimed the marker on age
// alone would let a second writer into the same critical section, and the
// two writers would then save configurations derived from different
// snapshots — an account silently lost.
//
// The protocol therefore has four rules:
//
//   - A live owner keeps exclusivity: it heartbeats, so its lock never looks
//     abandoned and a waiter never takes it away.
//   - A waiter that gives up does not break the lock: the timeout returns an
//     error and leaves the owner's marker in place.
//   - A crashed owner is recoverable: the heartbeat stops with the process,
//     the timestamp ages, and the lock is broken once it is stale.
//   - An owner never removes somebody else's lock: it removes the marker
//     only while it still carries its own token.
//
// The heartbeat is a goroutine that only reads and timestamps the marker
// file, so it keeps running while the owner is blocked in a slow critical
// section. It stops only when the owner is done — or when the lock file
// itself stops responding, in which case a waiter cannot break the lock
// either (it would be blocked on the same file).

// lockTimeout bounds how long a writer waits for the lock before giving up.
// The critical sections are a few hundred microseconds (read + JSON encode +
// rename), so a multi-second budget is generous.
const lockTimeout = 5 * time.Second

// lockRetryDelay is the pause between lock acquisition attempts.
const lockRetryDelay = 20 * time.Millisecond

// lockHeartbeatInterval is how often the owner refreshes the timestamp of
// the lock file while it holds the lock.
const lockHeartbeatInterval = time.Second

// lockStaleAfter is how long a lock may go without a heartbeat before it is
// treated as abandoned. It spans several heartbeats, so a live owner is never
// mistaken for a dead one, while a crashed owner is recovered within a few
// seconds.
const lockStaleAfter = 3 * lockHeartbeatInterval

// configLockFile guards the configuration file.
const configLockFile = "config.lock"

// tokenLockFile guards the access-token cache.
const tokenLockFile = "token-cache.lock"

// lockPath returns the path of a named lock file.
func lockPath(name string) string {
	return filepath.Join(Dir(), name)
}

// withFileLock runs fn under the process lock and maintains the compatibility
// marker. A contender cannot observe or recover a marker until the process lock
// is held. All current-version contenders share the same acquisition deadline.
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
	guard, err := os.OpenFile(path+".guard", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("opening state lock guard: %w", err)
	}
	defer func() { _ = guard.Close() }()
	for {
		locked, err := tryStateGuard(guard)
		if err != nil {
			return fmt.Errorf("acquiring state lock guard: %w", err)
		}
		if locked {
			defer unlockStateGuard(guard)
			break
		}
		if time.Now().After(deadline) {
			owner, ownerErr := readLockOwner(path)
			return stateLockTimeout(path, owner, ownerErr)
		}
		time.Sleep(lockRetryDelay)
	}
	for {
		token, err := randomID()
		if err != nil {
			return fmt.Errorf("acquiring state lock: %w", err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d %s\n", os.Getpid(), token)
			created, _ := f.Stat()
			_ = f.Close()
			stop := startLockHeartbeat(path, token)
			defer func() {
				stop()
				releaseLock(path, token, created)
			}()
			return fn()
		}
		if !os.IsExist(err) {
			return fmt.Errorf("acquiring state lock: %w", err)
		}
		// The lock exists. A live owner heartbeats, so a marker that has not
		// been refreshed for a while belongs to an owner that is gone.
		owner, ownerErr := readLockOwner(path)
		if ownerErr == nil && owner.age > lockStaleAfter {
			if breakStaleLock(path, owner) {
				continue
			}
		}
		if time.Now().After(deadline) {
			// Give up WITHOUT breaking the lock: the owner may still be
			// working — and taking its lock away would let two writers into
			// the same critical section.
			return stateLockTimeout(path, owner, ownerErr)
		}
		time.Sleep(lockRetryDelay)
	}
}

func stateLockTimeout(path string, owner lockOwner, ownerErr error) error {
	pid := ""
	if ownerErr == nil && owner.pid > 0 {
		pid = fmt.Sprintf(" (held by pid %d)", owner.pid)
	}
	return fmt.Errorf("acquiring state lock: timed out after %s%s; did not remove the holder's lock at %s", lockTimeout, pid, path)
}

// lockOwner describes what a lock file says about its owner.
type lockOwner struct {
	// pid is the process that created the lock.
	pid int
	// token identifies this acquisition of the lock.
	token string
	// age is how long ago the owner last confirmed it is alive.
	age time.Duration
	// info identifies the lock file, so a lock that was replaced in the
	// meantime can be told apart from the one that was inspected.
	info os.FileInfo
}

// readLockOwner inspects a lock file.
func readLockOwner(path string) (lockOwner, error) {
	f, err := os.Open(path)
	if err != nil {
		return lockOwner{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return lockOwner{}, err
	}
	pid, token, err := readLockFields(f)
	if err != nil {
		return lockOwner{}, err
	}
	return lockOwner{
		pid:   pid,
		token: token,
		age:   time.Since(info.ModTime()),
		info:  info,
	}, nil
}

// readLockFields reads the pid and the token from an open lock file.
func readLockFields(f *os.File) (int, string, error) {
	data, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return 0, "", err
	}
	fields := strings.Fields(string(data))
	pid := 0
	token := ""
	if len(fields) > 0 {
		pid, _ = strconv.Atoi(fields[0])
	}
	if len(fields) > 1 {
		token = fields[1]
	}
	return pid, token, nil
}

// startLockHeartbeat keeps the timestamp of the lock file fresh while the
// owner holds it, so a slow critical section is never mistaken for an
// abandoned lock. It stops as soon as the lock is no longer ours.
func startLockHeartbeat(path, token string) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(lockHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if !touchLock(path, token) {
					return
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// touchLock refreshes the timestamp of the lock file while it still carries
// the given token. It reports whether the lock is still ours.
func touchLock(path, token string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_, current, err := readLockFields(f)
	_ = f.Close()
	if err != nil || current != token {
		return false
	}
	now := time.Now()
	return os.Chtimes(path, now, now) == nil
}

// releaseLock removes the lock file — but only while it still carries the
// given token and is still the very file this owner created. A lock that was
// broken and taken over in the meantime belongs to somebody else and must
// survive our exit.
func releaseLock(path, token string, created os.FileInfo) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	info, statErr := f.Stat()
	_, current, fieldsErr := readLockFields(f)
	_ = f.Close()
	if fieldsErr != nil || current != token {
		return
	}
	if statErr == nil && created != nil && !os.SameFile(created, info) {
		// The file at this path is not the one we created: it belongs to a
		// new owner.
		return
	}
	_ = os.Remove(path)
}

// breakStaleLock removes a lock file whose owner stopped heartbeating.
//
// The caller must hold the persistent guard from before reading seen until
// after its critical section. The identity check remains a precaution for
// legacy processes which only understand the marker.
func breakStaleLock(path string, seen lockOwner) bool {
	suffix, err := randomID()
	if err != nil {
		return false
	}
	aside := path + ".stale-" + suffix
	if err := os.Rename(path, aside); err != nil {
		// The lock vanished or the platform refused the move: try again.
		return false
	}
	info, err := os.Stat(aside)
	if err != nil {
		return false
	}
	if seen.info == nil || !os.SameFile(seen.info, info) {
		// We moved a lock that is not the stale one we inspected: put it
		// back rather than deleting somebody else's lock.
		if err := os.Rename(aside, path); err != nil {
			// The path was taken again while the lock was aside. The
			// displaced lock stays where it is; its owner will not remove
			// the new owner's lock either (the token no longer matches).
			return false
		}
		return false
	}
	_ = os.Remove(aside)
	return true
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
