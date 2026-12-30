package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const maintenanceMaxStatsBytes = 4 << 20

type cliAcceptResult struct {
	ID       string `json:"id"`
	Accepted bool   `json:"accepted"`
}

type cliGCResult struct {
	OK         bool `json:"ok"`
	ActiveJobs int  `json:"active_jobs"`
}

type cliExternalStats struct {
	Exists bool  `json:"exists"`
	Bytes  int64 `json:"bytes"`
}

type cliStatsResult struct {
	Stats         json.RawMessage  `json:"stats"`
	TotalBytes    int64            `json:"total_bytes"`
	Directories   map[string]int64 `json:"directories"`
	Conversations cliExternalStats `json:"conversations"`
}

func cliCmdAccept(args []string, stdout io.Writer) error {
	id, err := cliParseSingleID("accept", args)
	if err != nil {
		return err
	}
	if strings.ContainsAny(id, "/\\") || id == "." || id == ".." {
		return fmt.Errorf("invalid job id %q", id)
	}
	home, err := queueHomeDir()
	if err != nil {
		return err
	}
	if err := maintenanceRejectSymlink(home); err != nil {
		return err
	}
	if err := queueWithFileLock(home, func() error {
		for _, p := range []string{
			filepath.Join(home, "artifacts"),
			filepath.Join(home, "history"),
			filepath.Join(home, "artifacts", id+".json"),
			filepath.Join(home, "history", id+".json"),
		} {
			if err := maintenanceRejectSymlink(p); err != nil {
				return err
			}
		}
		if err := storeAccept(home, id); err != nil {
			return err
		}
		sum, ok, e := storeQueueReadSummaryIfExists(home, id)
		if e != nil || !ok || !sum.AcceptedAt.IsZero() {
			return e
		}
		sum.AcceptedAt = time.Now().UTC()
		return storeAtomic(filepath.Join(home, storeQueueHistoryDir, id+".json"), sum)
	}); err != nil {
		return err
	}
	return cliWriteJSON(stdout, cliAcceptResult{
		ID:       id,
		Accepted: true,
	})
}

func cliCmdGC(args []string, stdout io.Writer) error {
	if err := cliCheckNoArgs("gc", args); err != nil {
		return err
	}
	home, err := queueHomeDir()
	if err != nil {
		return err
	}
	if err := maintenanceRejectSymlink(home); err != nil {
		return err
	}
	var activeCount int
	if err := queueWithFileLock(home, func() error {
		jobs, err := queueReadHot(home)
		if err != nil {
			return err
		}
		active := make([]Job, 0, len(jobs))
		for _, job := range jobs {
			if job.State == "queued" || job.State == "running" {
				active = append(active, job)
			}
		}
		activeCount = len(active)
		return storeCollect(home, active, time.Now().UTC(), true)
	}); err != nil {
		return err
	}
	return cliWriteJSON(stdout, cliGCResult{
		OK:         true,
		ActiveJobs: activeCount,
	})
}

func cliCmdStats(args []string, stdout io.Writer) error {
	if len(args) > 0 {
		return projectView(args, stdout, true)
	}
	home, err := queueHomeDir()
	if err != nil {
		return err
	}
	if err := maintenanceRejectSymlink(home); err != nil {
		return err
	}
	statsJSON, err := maintenanceReadStatsJSON(home)
	if err != nil {
		return err
	}
	totalBytes, dirs, err := maintenanceMeasureHome(home)
	if err != nil {
		return err
	}
	conversations, err := maintenanceMeasureConversations()
	if err != nil {
		return err
	}
	return cliWriteJSON(stdout, cliStatsResult{
		Stats:         statsJSON,
		TotalBytes:    totalBytes,
		Directories:   dirs,
		Conversations: conversations,
	})
}

func maintenanceRejectSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink not allowed: %s", filepath.Base(path))
	}
	return nil
}

func maintenanceReadStatsJSON(home string) (json.RawMessage, error) {
	path := filepath.Join(home, "stats.json")
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return json.RawMessage("{}"), nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("symlink not allowed: stats.json")
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("stats.json is not a regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return json.RawMessage("{}"), nil
		}
		if errors.Is(err, syscall.ELOOP) {
			return nil, errors.New("symlink not allowed: stats.json")
		}
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("stats.json is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maintenanceMaxStatsBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maintenanceMaxStatsBytes {
		return nil, errors.New("stats.json exceeds size limit")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return json.RawMessage("{}"), nil
	}
	if !json.Valid(trimmed) {
		return nil, errors.New("invalid stats.json")
	}
	return json.RawMessage(trimmed), nil
}

func maintenanceOpenDirNoFollow(dir string) (*os.File, bool, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, false, fmt.Errorf("symlink not allowed: %s", filepath.Base(dir))
	}
	if !info.IsDir() {
		return nil, false, fmt.Errorf("expected directory: %s", filepath.Base(dir))
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if errors.Is(err, syscall.ELOOP) {
			return nil, false, fmt.Errorf("symlink not allowed: %s", filepath.Base(dir))
		}
		return nil, false, err
	}
	return f, true, nil
}

func maintenanceMeasureDir(dir string) (int64, bool, error) {
	f, exists, err := maintenanceOpenDirNoFollow(dir)
	if err != nil || !exists {
		return 0, exists, err
	}
	entries, err := f.ReadDir(-1)
	closeErr := f.Close()
	if err != nil {
		return 0, true, err
	}
	if closeErr != nil {
		return 0, true, closeErr
	}
	var total int64
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return 0, true, fmt.Errorf("symlink not allowed: %s", entry.Name())
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, true, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return 0, true, fmt.Errorf("symlink not allowed: %s", entry.Name())
		}
		if info.IsDir() {
			subBytes, _, err := maintenanceMeasureDir(filepath.Join(dir, entry.Name()))
			if err != nil {
				return 0, true, err
			}
			total += subBytes
			continue
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total, true, nil
}

func maintenanceMeasureHome(home string) (int64, map[string]int64, error) {
	dirs := map[string]int64{
		"artifacts": 0,
		"history":   0,
		"tmp":       0,
	}
	f, exists, err := maintenanceOpenDirNoFollow(home)
	if err != nil || !exists {
		return 0, dirs, err
	}
	entries, err := f.ReadDir(-1)
	closeErr := f.Close()
	if err != nil {
		return 0, nil, err
	}
	if closeErr != nil {
		return 0, nil, closeErr
	}
	var total int64
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return 0, nil, fmt.Errorf("symlink not allowed: %s", entry.Name())
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return 0, nil, fmt.Errorf("symlink not allowed: %s", entry.Name())
		}
		if info.IsDir() {
			subBytes, _, err := maintenanceMeasureDir(filepath.Join(home, entry.Name()))
			if err != nil {
				return 0, nil, err
			}
			dirs[entry.Name()] = subBytes
			total += subBytes
			continue
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total, dirs, nil
}

func maintenanceMeasureConversations() (cliExternalStats, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return cliExternalStats{}, err
	}
	p1 := filepath.Join(userHome, ".gemini")
	p2 := filepath.Join(p1, "antigravity-cli")
	p3 := filepath.Join(p2, "conversations")
	for _, p := range []string{p1, p2} {
		info, err := os.Lstat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return cliExternalStats{}, nil
			}
			return cliExternalStats{}, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return cliExternalStats{}, fmt.Errorf("symlink not allowed: %s", filepath.Base(p))
		}
		if !info.IsDir() {
			return cliExternalStats{}, fmt.Errorf("expected directory: %s", filepath.Base(p))
		}
	}
	total, exists, err := maintenanceMeasureDir(p3)
	if err != nil {
		return cliExternalStats{}, err
	}
	return cliExternalStats{
		Exists: exists,
		Bytes:  total,
	}, nil
}
