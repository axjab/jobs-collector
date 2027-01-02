package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const (
	accessWriteExecute = 0x2 | 0x1 // W_OK | X_OK
	diskFailBytes      = 10 << 20
	diskWarnBytes      = 100 << 20
)

func (c *checker) storageChecks(context.Context) []Check {
	return []Check{
		c.folder("state_dir", "State folder", c.cfg.Paths.StateDir),
		c.folder("spool_dir", "Spool folder", c.cfg.Paths.SpoolDir),
		c.disk(),
	}
}

func (c *checker) folder(name, label, path string) Check {
	check := Check{Name: name, Label: label, Status: Fail}
	path, err := filepath.Abs(path)
	if err != nil {
		check.Message, check.Advice = err.Error(), "Give the daemon's user write access."
		return check
	}
	found, info, err := existingDir(path)
	switch {
	case err != nil:
		check.Message, check.Advice = err.Error(), "Give the daemon's user write access."
		return check
	case found != path && c.daemonUp():
		check.Message = "missing: " + path
		check.Advice = "Restart the daemon; it creates the folder."
		return check
	case !info.IsDir():
		check.Message = "not a folder: " + found
		check.Advice = "Remove the file or change the path in the config."
		return check
	}
	if err := syscall.Access(found, accessWriteExecute); err != nil {
		check.Message = fmt.Sprintf("no write access to %s: %v", found, err)
		check.Advice = "Give the daemon's user write access."
		return check
	}
	check.Status, check.Message = OK, path
	if found != path {
		check.Message = "will be created: " + path
		return check
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); ok && int(owner.Uid) != os.Getuid() {
		check.Status = Warn
		check.Message = fmt.Sprintf("%s is owned by uid %d", path, owner.Uid)
		check.Advice = "Access was checked as the wrong user. Run doctor as the daemon's user."
	}
	return check
}

// disk reports the lower free space of the state and spool filesystems.
func (c *checker) disk() Check {
	check := Check{Name: "disk", Label: "Free space", Status: OK}
	const advice = "Free up space. The daemon stops when it cannot save its state."
	lowest := int64(-1)
	for _, path := range []string{c.cfg.Paths.StateDir, c.cfg.Paths.SpoolDir} {
		abs, err := filepath.Abs(path)
		if err == nil {
			abs, _, err = existingDir(abs)
		}
		var fsStat syscall.Statfs_t
		if err == nil {
			err = syscall.Statfs(abs, &fsStat)
		}
		if err != nil {
			check.Status, check.Message, check.Advice = Warn, err.Error(), "Check that the configured paths are accessible."
			return check
		}
		if free := int64(fsStat.Bavail) * int64(fsStat.Bsize); lowest < 0 || free < lowest {
			lowest = free
		}
	}
	check.Message = formatBytes(lowest) + " free"
	switch {
	case lowest < diskFailBytes:
		check.Status, check.Advice = Fail, advice
	case lowest < diskWarnBytes:
		check.Status, check.Advice = Warn, advice
	}
	return check
}
