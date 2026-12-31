package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	storeQueueLegacyFile   = "queue.json"
	storeQueueActiveFile   = "active.json"
	storeQueueHistoryDir   = "history"
	storeQueueArtifactsDir = "artifacts"
	storeQueueTmpPrefix    = ".relay-atomic-v1-"
	storeQueueTmpMaxAge    = 5 * time.Minute
)

type storeQueueSummary struct {
	Job
	Order int64 `json:"order,omitempty"`
}

type storeQueueOrderedJob struct {
	job        Job
	order      int64
	fromActive bool
	activeIdx  int
}

var (
	storeQueueOrderMu   sync.Mutex
	storeQueueLastOrder int64
)

func storeAtomic(path string, v any) error {
	return storeAtomicWrite(path, v, false)
}

func storeAtomicWrite(path string, v any, skipIfEqual bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("path must not be empty")
	}
	cleanPath := filepath.Clean(path)
	dir := filepath.Dir(cleanPath)
	if err := storeQueueEnsureDirPath(dir); err != nil {
		return err
	}
	if err := storeQueueCheckTargetNoSymlink(cleanPath); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if skipIfEqual {
		existing, err := storeQueueReadFileNoSymlink(cleanPath)
		if err == nil {
			if bytes.Equal(existing, data) {
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	tmp, err := os.CreateTemp(dir, storeQueueTmpPrefix+"*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := storeQueueCheckTargetNoSymlink(cleanPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		return err
	}
	ok = true
	if d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func cleanRelayAtomicTemps(home string, now time.Time) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("relay home must not be empty")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cleanHome := filepath.Clean(home)
	fi, err := os.Lstat(cleanHome)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil
	}
	euid := os.Geteuid()
	if euid < 0 {
		return nil
	}
	uid := uint32(euid)

	homeRoot, err := os.OpenRoot(cleanHome)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer homeRoot.Close()

	if err := cleanRelayAtomicTempRoot(homeRoot, fi, uid, now); err != nil {
		return err
	}
	for _, subdir := range []string{storeQueueHistoryDir, storeQueueArtifactsDir} {
		if err := cleanRelayAtomicTempSubdir(homeRoot, subdir, uid, now); err != nil {
			return err
		}
	}
	return nil
}

func cleanRelayAtomicTempSubdir(homeRoot *os.Root, subdir string, uid uint32, now time.Time) error {
	fi, err := homeRoot.Lstat(subdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil
	}
	subRoot, err := homeRoot.OpenRoot(subdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer subRoot.Close()
	return cleanRelayAtomicTempRoot(subRoot, fi, uid, now)
}

func cleanRelayAtomicTempRoot(root *os.Root, expected os.FileInfo, uid uint32, now time.Time) error {
	d, err := root.Open(".")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	dFI, err := d.Stat()
	if err != nil {
		_ = d.Close()
		return err
	}
	if !os.SameFile(expected, dFI) {
		_ = d.Close()
		return nil
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !isRelayAtomicTempName(name) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		fi, err := root.Lstat(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if !relayAtomicTempEligible(fi, uid, now) {
			continue
		}
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func isRelayAtomicTempName(name string) bool {
	if !strings.HasPrefix(name, storeQueueTmpPrefix) {
		return false
	}
	suffix := name[len(storeQueueTmpPrefix):]
	if len(suffix) == 0 {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		if suffix[i] < '0' || suffix[i] > '9' {
			return false
		}
	}
	return true
}

func relayAtomicTempEligible(fi os.FileInfo, uid uint32, now time.Time) bool {
	if fi == nil || !fi.Mode().IsRegular() || fi.Mode() != 0o600 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return false
	}
	if st.Uid != uid || st.Nlink != 1 {
		return false
	}
	return now.Sub(fi.ModTime()) > storeQueueTmpMaxAge
}

func queueReadHot(home string, ids ...string) ([]Job, error) {
	wantFull := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !queueValidID(id) {
			return nil, fmt.Errorf("invalid job id %q", id)
		}
		wantFull[id] = true
	}
	exists, err := storeQueueCheckHome(home)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []Job{}, nil
	}
	if err := storeQueueEnsureMigrated(home); err != nil {
		return nil, err
	}

	rawActive, err := storeQueueReadActive(home)
	if err != nil {
		return nil, err
	}

	loaded := make(map[string]storeQueueOrderedJob, len(rawActive)+len(ids))
	depQueue := make([]string, 0, len(rawActive)+len(ids))

	for idx, j := range rawActive {
		sum, ok, err := storeQueueReadSummaryIfExists(home, j.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			chosen := sum.Job
			if wantFull[j.ID] {
				chosen, err = storeQueueLoadJobWithArtifact(home, sum.Job)
				if err != nil {
					return nil, err
				}
			}
			loaded[j.ID] = storeQueueOrderedJob{job: chosen, order: sum.Order}
			depQueue = append(depQueue, chosen.Request.Depends...)
			continue
		}
		art, ok, err := storeQueueReadArtifactIfExists(home, j.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			chosen := art
			if !wantFull[j.ID] {
				chosen = storeQueueStripBody(art)
			}
			loaded[j.ID] = storeQueueOrderedJob{job: chosen}
			depQueue = append(depQueue, chosen.Request.Depends...)
			continue
		}
		loaded[j.ID] = storeQueueOrderedJob{job: j, fromActive: true, activeIdx: idx}
		depQueue = append(depQueue, j.Request.Depends...)
	}

	for _, id := range ids {
		if _, ok := loaded[id]; ok {
			continue
		}
		sum, ok, err := storeQueueReadSummaryIfExists(home, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		full, err := storeQueueLoadJobWithArtifact(home, sum.Job)
		if err != nil {
			return nil, err
		}
		loaded[id] = storeQueueOrderedJob{job: full, order: sum.Order}
		depQueue = append(depQueue, full.Request.Depends...)
	}

	visited := make(map[string]struct{}, len(loaded))
	for id := range loaded {
		visited[id] = struct{}{}
	}
	for len(depQueue) > 0 {
		depID := depQueue[0]
		depQueue = depQueue[1:]
		if _, seen := visited[depID]; seen {
			continue
		}
		visited[depID] = struct{}{}
		if !queueValidID(depID) {
			return nil, fmt.Errorf("invalid dependency id %q", depID)
		}
		sum, ok, err := storeQueueReadSummaryIfExists(home, depID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		loaded[depID] = storeQueueOrderedJob{job: sum.Job, order: sum.Order}
		depQueue = append(depQueue, sum.Job.Request.Depends...)
	}

	return storeQueueSortJobs(loaded), nil
}

func queueReadJobs(home string) ([]Job, error) {
	exists, err := storeQueueCheckHome(home)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []Job{}, nil
	}
	if err := storeQueueEnsureMigrated(home); err != nil {
		return nil, err
	}

	loaded := make(map[string]storeQueueOrderedJob)
	histDir := filepath.Join(home, storeQueueHistoryDir)
	histExists, err := storeQueueCheckDirNoSymlink(histDir)
	if err != nil {
		return nil, err
	}
	if histExists {
		d, err := os.OpenFile(histDir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return nil, err
		}
		fi, err := d.Stat()
		if err != nil {
			_ = d.Close()
			return nil, err
		}
		if !fi.IsDir() {
			_ = d.Close()
			return nil, fmt.Errorf("path %q is not a directory", histDir)
		}
		entries, err := d.ReadDir(-1)
		_ = d.Close()
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.Type()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("refusing to follow symlink %q", filepath.Join(histDir, name))
			}
			if isRelayAtomicTempName(name) || strings.HasPrefix(name, ".tmp-") {
				continue
			}
			if !strings.HasSuffix(name, ".json") {
				return nil, fmt.Errorf("unexpected file in history: %q", name)
			}
			id := strings.TrimSuffix(name, ".json")
			if !queueValidID(id) {
				return nil, fmt.Errorf("invalid history job id %q", id)
			}
			sum, ok, err := storeQueueReadSummaryIfExists(home, id)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			loaded[id] = storeQueueOrderedJob{job: sum.Job, order: sum.Order}
		}
	}

	rawActive, err := storeQueueReadActive(home)
	if err != nil {
		return nil, err
	}
	for idx, j := range rawActive {
		if _, exists := loaded[j.ID]; exists {
			continue
		}
		sum, ok, err := storeQueueReadSummaryIfExists(home, j.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			loaded[j.ID] = storeQueueOrderedJob{job: sum.Job, order: sum.Order}
			continue
		}
		art, ok, err := storeQueueReadArtifactIfExists(home, j.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			loaded[j.ID] = storeQueueOrderedJob{job: storeQueueStripBody(art)}
			continue
		}
		loaded[j.ID] = storeQueueOrderedJob{job: j, fromActive: true, activeIdx: idx}
	}

	return storeQueueSortJobs(loaded), nil
}

func queueWriteJobs(home string, jobs []Job) error {
	if err := storeQueueEnsureHome(home); err != nil {
		return err
	}
	if err := storeQueueEnsureMigrated(home); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(jobs))
	for i := range jobs {
		if err := storeQueueValidateJob(jobs[i], false); err != nil {
			return err
		}
		if _, dup := seen[jobs[i].ID]; dup {
			return fmt.Errorf("duplicate job id %q", jobs[i].ID)
		}
		seen[jobs[i].ID] = struct{}{}
	}

	activeJobs := make([]Job, 0, len(jobs))
	baseOrder := storeQueueNextOrderBase(len(jobs))

	for i := range jobs {
		j := jobs[i]
		archived, err := storeQueueHistoryExists(home, j.ID)
		if err != nil {
			return err
		}
		if archived {
			continue
		}
		if storeQueueIsTerminalState(j.State) {
			if err := storeQueueArchiveJob(home, j, baseOrder+int64(i)); err != nil {
				return err
			}
			continue
		}
		art, ok, err := storeQueueReadArtifactIfExists(home, j.ID)
		if err != nil {
			return err
		}
		if ok {
			if err := storeQueueArchiveJob(home, art, baseOrder+int64(i)); err != nil {
				return err
			}
			continue
		}
		activeJobs = append(activeJobs, queueCloneJob(j))
	}

	if err := storeAtomicWrite(filepath.Join(home, storeQueueActiveFile), queueStore{Jobs: activeJobs}, true); err != nil {
		return err
	}
	return storeCollect(home, activeJobs, time.Now().UTC(), false)
}

func storeAccept(home, id string) error {
	if !queueValidID(id) {
		return fmt.Errorf("invalid job id %q", id)
	}
	exists, err := storeQueueCheckHome(home)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("job %s not found", id)
	}
	if err := storeQueueEnsureMigrated(home); err != nil {
		return err
	}

	sum, ok, err := storeQueueReadSummaryIfExists(home, id)
	if err != nil {
		return err
	}
	if ok {
		if !releaseOK(sum.Job) {
			return errors.New("offline verification required")
		}
		if sum.State != queueStateSucceeded {
			return fmt.Errorf("cannot accept job %s in state %s", id, sum.State)
		}
		art, artOK, err := storeQueueReadArtifactIfExists(home, id)
		if err != nil {
			return err
		}
		if !artOK {
			return nil
		}
		if art.State != queueStateSucceeded {
			return fmt.Errorf("artifact %s state mismatch: %s", id, art.State)
		}
		if art.Request.Prompt == "" {
			return nil
		}
		art.Request.Prompt = ""
		for i := range art.Mail.Messages {
			art.Mail.Messages[i].Text = ""
		}
		art.Request.Targets = nil
		return storeAtomic(filepath.Join(home, storeQueueArtifactsDir, id+".json"), art)
	}

	rawActive, err := storeQueueReadActive(home)
	if err != nil {
		return err
	}
	for i := range rawActive {
		if rawActive[i].ID != id {
			continue
		}
		art, artOK, err := storeQueueReadArtifactIfExists(home, id)
		if err != nil {
			return err
		}
		if artOK {
			if art.State != queueStateSucceeded {
				return fmt.Errorf("cannot accept job %s in state %s", id, art.State)
			}
			if art.Request.Prompt == "" {
				return nil
			}
			art.Request.Prompt = ""
			for i := range art.Mail.Messages {
				art.Mail.Messages[i].Text = ""
			}
			art.Request.Targets = nil
			return storeAtomic(filepath.Join(home, storeQueueArtifactsDir, id+".json"), art)
		}
		return fmt.Errorf("cannot accept job %s in state %s", id, rawActive[i].State)
	}

	return fmt.Errorf("job %s not found", id)
}

func storeQueueEnsureMigrated(home string) error {
	legacyPath := filepath.Join(home, storeQueueLegacyFile)
	fi, err := os.Lstat(legacyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to follow symlink %q", legacyPath)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("refusing to read non-regular file %q", legacyPath)
	}

	legacyJobs, err := storeQueueReadQueueStore(legacyPath, false)
	if err != nil {
		return err
	}

	activePath := filepath.Join(home, storeQueueActiveFile)
	activeExists := false
	var existingActive []Job
	if afi, err := os.Lstat(activePath); err == nil {
		if afi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symlink %q", activePath)
		}
		if !afi.Mode().IsRegular() {
			return fmt.Errorf("refusing to read non-regular file %q", activePath)
		}
		existingActive, err = storeQueueReadQueueStore(activePath, true)
		if err != nil {
			return err
		}
		activeExists = true
	} else if !os.IsNotExist(err) {
		return err
	}

	if activeExists {
		activeIDs := make(map[string]struct{}, len(existingActive))
		for i := range existingActive {
			activeIDs[existingActive[i].ID] = struct{}{}
		}
		for i := range legacyJobs {
			j := legacyJobs[i]
			if storeQueueIsTerminalState(j.State) {
				continue
			}
			archived, err := storeQueueHistoryExists(home, j.ID)
			if err != nil {
				return err
			}
			if archived {
				continue
			}
			_, ok, err := storeQueueReadArtifactIfExists(home, j.ID)
			if err != nil {
				return err
			}
			if ok {
				continue
			}
			if _, ok := activeIDs[j.ID]; !ok {
				return fmt.Errorf("refusing to migrate %q: active job %s is missing from %q", legacyPath, j.ID, activePath)
			}
		}
	}

	baseOrder := storeQueueNextOrderBase(len(legacyJobs))
	activeJobs := make([]Job, 0, len(legacyJobs))
	for i := range legacyJobs {
		j := legacyJobs[i]
		archived, err := storeQueueHistoryExists(home, j.ID)
		if err != nil {
			return err
		}
		if archived {
			continue
		}
		if storeQueueIsTerminalState(j.State) {
			if err := storeQueueArchiveJob(home, j, baseOrder+int64(i)); err != nil {
				return err
			}
			continue
		}
		art, ok, err := storeQueueReadArtifactIfExists(home, j.ID)
		if err != nil {
			return err
		}
		if ok {
			if err := storeQueueArchiveJob(home, art, baseOrder+int64(i)); err != nil {
				return err
			}
			continue
		}
		activeJobs = append(activeJobs, queueCloneJob(j))
	}

	if !activeExists {
		if err := storeAtomic(activePath, queueStore{Jobs: activeJobs}); err != nil {
			return err
		}
	}
	return storeQueueRemoveRegularNoSymlink(home, storeQueueLegacyFile)
}

func storeQueueArchiveJob(home string, j Job, order int64) error {
	if !queueValidID(j.ID) {
		return fmt.Errorf("invalid job id %q", j.ID)
	}
	if !storeQueueIsTerminalState(j.State) {
		return fmt.Errorf("cannot archive non-terminal job %s in state %s", j.ID, j.State)
	}
	archived, err := storeQueueHistoryExists(home, j.ID)
	if err != nil {
		return err
	}
	if archived {
		return nil
	}
	if err := storeQueueEnsureSubdir(home, storeQueueArtifactsDir); err != nil {
		return err
	}
	if err := storeQueueEnsureSubdir(home, storeQueueHistoryDir); err != nil {
		return err
	}

	art, artExists, err := storeQueueReadArtifactIfExists(home, j.ID)
	if err != nil {
		return err
	}
	recordJob := j
	if artExists {
		recordJob = art
	} else {
		artPath := filepath.Join(home, storeQueueArtifactsDir, j.ID+".json")
		if err := storeAtomic(artPath, j); err != nil {
			return err
		}
	}

	if err := storeRecord(home, recordJob); err != nil {
		return err
	}

	histPath := filepath.Join(home, storeQueueHistoryDir, j.ID+".json")
	sum := storeQueueMakeSummary(recordJob, order)
	return storeAtomic(histPath, sum)
}

func storeQueueReadActive(home string) ([]Job, error) {
	path := filepath.Join(home, storeQueueActiveFile)
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return []Job{}, nil
		}
		return nil, err
	}
	jobs, err := storeQueueReadQueueStore(path, true)
	if err != nil {
		return nil, err
	}
	for i := range jobs {
		id := jobs[i].ID
		archived, err := storeQueueHistoryExists(home, id)
		if err != nil {
			return nil, err
		}
		if archived {
			continue
		}
		art, ok, err := storeQueueReadArtifactIfExists(home, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if err := storeQueueArchiveJob(home, art, storeQueueNextOrderBase(1)); err != nil {
			return nil, err
		}
	}
	return jobs, nil
}

func storeQueueReadQueueStore(path string, activeOnly bool) ([]Job, error) {
	data, err := storeQueueReadFileNoSymlink(path)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("invalid queue json in %q", path)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, err
	}
	if _, ok := obj["jobs"]; !ok {
		return nil, fmt.Errorf("missing jobs field in %q", path)
	}
	var store queueStore
	if err := json.Unmarshal(trimmed, &store); err != nil {
		return nil, err
	}
	if store.Jobs == nil {
		return []Job{}, nil
	}
	seen := make(map[string]struct{}, len(store.Jobs))
	for i := range store.Jobs {
		if err := storeQueueValidateJob(store.Jobs[i], activeOnly); err != nil {
			return nil, fmt.Errorf("invalid job in %q: %w", path, err)
		}
		if _, dup := seen[store.Jobs[i].ID]; dup {
			return nil, fmt.Errorf("duplicate job id %q in %q", store.Jobs[i].ID, path)
		}
		seen[store.Jobs[i].ID] = struct{}{}
	}
	return store.Jobs, nil
}

func storeQueueHistoryExists(home, id string) (bool, error) {
	if !queueValidID(id) {
		return false, fmt.Errorf("invalid job id %q", id)
	}
	histDir := filepath.Join(home, storeQueueHistoryDir)
	exists, err := storeQueueCheckDirNoSymlink(histDir)
	if err != nil || !exists {
		return false, err
	}
	path := filepath.Join(histDir, id+".json")
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("refusing to follow symlink %q", path)
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("path %q is not a regular file", path)
	}
	return true, nil
}

func storeQueueReadSummaryIfExists(home, id string) (storeQueueSummary, bool, error) {
	if !queueValidID(id) {
		return storeQueueSummary{}, false, fmt.Errorf("invalid job id %q", id)
	}
	histDir := filepath.Join(home, storeQueueHistoryDir)
	exists, err := storeQueueCheckDirNoSymlink(histDir)
	if err != nil || !exists {
		return storeQueueSummary{}, false, err
	}
	path := filepath.Join(histDir, id+".json")
	data, err := storeQueueReadFileNoSymlink(path)
	if err != nil {
		if os.IsNotExist(err) {
			return storeQueueSummary{}, false, nil
		}
		return storeQueueSummary{}, false, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return storeQueueSummary{}, false, fmt.Errorf("invalid summary json in %q", path)
	}
	var sum storeQueueSummary
	if err := json.Unmarshal(trimmed, &sum); err != nil {
		return storeQueueSummary{}, false, err
	}
	if sum.ID != id {
		return storeQueueSummary{}, false, fmt.Errorf("summary id mismatch in %q: got %q", path, sum.ID)
	}
	if sum.Order < 0 {
		return storeQueueSummary{}, false, fmt.Errorf("invalid summary order in %q", path)
	}
	if err := storeQueueValidateTerminalJob(sum.Job); err != nil {
		return storeQueueSummary{}, false, fmt.Errorf("invalid summary in %q: %w", path, err)
	}
	sum.Request.Prompt = ""
	sum.Output = ""
	return sum, true, nil
}

func storeQueueReadArtifactIfExists(home, id string) (Job, bool, error) {
	if !queueValidID(id) {
		return Job{}, false, fmt.Errorf("invalid job id %q", id)
	}
	artDir := filepath.Join(home, storeQueueArtifactsDir)
	exists, err := storeQueueCheckDirNoSymlink(artDir)
	if err != nil || !exists {
		return Job{}, false, err
	}
	path := filepath.Join(artDir, id+".json")
	data, err := storeQueueReadFileNoSymlink(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Job{}, false, nil
		}
		return Job{}, false, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Job{}, false, fmt.Errorf("invalid artifact json in %q", path)
	}
	var job Job
	if err := json.Unmarshal(trimmed, &job); err != nil {
		return Job{}, false, err
	}
	if job.ID != id {
		return Job{}, false, fmt.Errorf("artifact id mismatch in %q: got %q", path, job.ID)
	}
	if err := storeQueueValidateTerminalJob(job); err != nil {
		return Job{}, false, fmt.Errorf("invalid artifact in %q: %w", path, err)
	}
	return job, true, nil
}

func storeQueueLoadJobWithArtifact(home string, summary Job) (Job, error) {
	art, ok, err := storeQueueReadArtifactIfExists(home, summary.ID)
	if err != nil {
		return Job{}, err
	}
	if !ok {
		return summary, nil
	}
	if art.State != summary.State {
		return Job{}, fmt.Errorf("artifact %s state mismatch: got %s want %s", summary.ID, art.State, summary.State)
	}
	art.Evidence = summary.Evidence
	art.Verification = summary.Verification
	art.AcceptedAt = summary.AcceptedAt
	return art, nil
}

func storeQueueStripBody(j Job) Job {
	c := queueCloneJob(j)
	c.Request.Prompt = ""
	for i := range c.Mail.Messages {
		c.Mail.Messages[i].Text = ""
	}
	c.Request.Targets = nil
	c.Output = ""
	return c
}

func storeQueueMakeSummary(j Job, order int64) storeQueueSummary {
	return storeQueueSummary{
		Job:   storeQueueStripBody(j),
		Order: order,
	}
}

func storeQueueIsActiveState(state string) bool {
	return state == queueStateQueued || state == queueStateRunning
}

func storeQueueIsTerminalState(state string) bool {
	switch state {
	case queueStateSucceeded, queueStateFailed, queueStateBlocked, queueStateInterrupted, queueStateCanceled:
		return true
	default:
		return false
	}
}

func storeQueueValidateJob(j Job, activeOnly bool) error {
	if !queueValidID(j.ID) {
		return fmt.Errorf("invalid job id %q", j.ID)
	}
	if activeOnly {
		if !storeQueueIsActiveState(j.State) {
			return fmt.Errorf("non-active job %s in state %q", j.ID, j.State)
		}
	} else if !storeQueueIsActiveState(j.State) && !storeQueueIsTerminalState(j.State) {
		return fmt.Errorf("invalid job %s state %q", j.ID, j.State)
	}
	for _, dep := range j.Request.Depends {
		if !queueValidID(dep) {
			return fmt.Errorf("invalid dependency id %q on job %s", dep, j.ID)
		}
	}
	return nil
}

func storeQueueValidateTerminalJob(j Job) error {
	if !queueValidID(j.ID) {
		return fmt.Errorf("invalid job id %q", j.ID)
	}
	if !storeQueueIsTerminalState(j.State) {
		return fmt.Errorf("non-terminal job %s in state %q", j.ID, j.State)
	}
	for _, dep := range j.Request.Depends {
		if !queueValidID(dep) {
			return fmt.Errorf("invalid dependency id %q on job %s", dep, j.ID)
		}
	}
	return nil
}

func storeQueueNextOrderBase(count int) int64 {
	if count <= 0 {
		return 0
	}
	now := time.Now().UTC().UnixNano()
	storeQueueOrderMu.Lock()
	if now <= storeQueueLastOrder {
		now = storeQueueLastOrder + 1
	}
	storeQueueLastOrder = now + int64(count) - 1
	storeQueueOrderMu.Unlock()
	return now
}

func storeQueueSortJobs(loaded map[string]storeQueueOrderedJob) []Job {
	if len(loaded) == 0 {
		return []Job{}
	}
	items := make([]storeQueueOrderedJob, 0, len(loaded))
	for _, item := range loaded {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		return storeQueueLessBase(items[i], items[j])
	})
	out := make([]Job, 0, len(items))
	for start := 0; start < len(items); {
		end := start + 1
		for end < len(items) && items[start].job.Created.Equal(items[end].job.Created) {
			end++
		}
		if end-start == 1 {
			out = append(out, items[start].job)
		} else {
			out = append(out, storeQueueTopoSortGroup(items[start:end])...)
		}
		start = end
	}
	return out
}

func storeQueueLessBase(a, b storeQueueOrderedJob) bool {
	if !a.job.Created.Equal(b.job.Created) {
		return a.job.Created.Before(b.job.Created)
	}
	if a.fromActive != b.fromActive {
		return !a.fromActive
	}
	if a.fromActive {
		if a.activeIdx != b.activeIdx {
			return a.activeIdx < b.activeIdx
		}
	} else {
		if a.order > 0 && b.order > 0 && a.order != b.order {
			return a.order < b.order
		}
		if (a.order > 0) != (b.order > 0) {
			return a.order > 0
		}
	}
	return a.job.ID < b.job.ID
}

func storeQueueTopoSortGroup(g []storeQueueOrderedJob) []Job {
	n := len(g)
	idxByID := make(map[string]int, n)
	for i := range g {
		idxByID[g[i].job.ID] = i
	}
	inDeg := make([]int, n)
	adj := make([][]int, n)
	hasEdge := false
	for i := range g {
		seenDep := make(map[int]struct{}, len(g[i].job.Request.Depends))
		for _, depID := range g[i].job.Request.Depends {
			depIdx, ok := idxByID[depID]
			if !ok || depIdx == i {
				continue
			}
			if _, dup := seenDep[depIdx]; dup {
				continue
			}
			seenDep[depIdx] = struct{}{}
			adj[depIdx] = append(adj[depIdx], i)
			inDeg[i]++
			hasEdge = true
		}
	}
	out := make([]Job, 0, n)
	if !hasEdge {
		for i := range g {
			out = append(out, g[i].job)
		}
		return out
	}
	done := make([]bool, n)
	for len(out) < n {
		picked := -1
		for i := 0; i < n; i++ {
			if !done[i] && inDeg[i] == 0 {
				picked = i
				break
			}
		}
		if picked < 0 {
			for i := 0; i < n; i++ {
				if !done[i] {
					done[i] = true
					out = append(out, g[i].job)
				}
			}
			break
		}
		done[picked] = true
		out = append(out, g[picked].job)
		for _, next := range adj[picked] {
			inDeg[next]--
		}
	}
	return out
}

func storeQueueCheckHome(home string) (bool, error) {
	if strings.TrimSpace(home) == "" {
		return false, errors.New("relay home must not be empty")
	}
	return storeQueueCheckDirNoSymlink(home)
}

func storeQueueEnsureHome(home string) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("relay home must not be empty")
	}
	return storeQueueEnsureDirPath(home)
}

func storeQueueEnsureDirPath(dir string) error {
	dir = filepath.Clean(dir)
	exists, err := storeQueueCheckDirNoSymlink(dir)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	exists, err = storeQueueCheckDirNoSymlink(dir)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("directory %q disappeared", dir)
	}
	return nil
}

func storeQueueEnsureSubdir(home, name string) error {
	if _, err := storeQueueCheckDirNoSymlink(home); err != nil {
		return err
	}
	dir := filepath.Join(filepath.Clean(home), name)
	exists, err := storeQueueCheckDirNoSymlink(dir)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	exists, err = storeQueueCheckDirNoSymlink(dir)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("directory %q disappeared", dir)
	}
	return nil
}

func storeQueueCheckDirNoSymlink(dir string) (bool, error) {
	dir = filepath.Clean(dir)
	fi, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("refusing to follow symlink directory %q", dir)
	}
	if !fi.IsDir() {
		return false, fmt.Errorf("path %q is not a directory", dir)
	}
	return true, nil
}

func storeQueueCheckTargetNoSymlink(path string) error {
	path = filepath.Clean(path)
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to write symlink %q", path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("refusing to write non-regular file %q", path)
	}
	return nil
}

func storeQueueReadFileNoSymlink(path string) ([]byte, error) {
	path = filepath.Clean(path)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to follow symlink %q", path)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing to read non-regular file %q", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi2, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi2.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing to read non-regular file %q", path)
	}
	return io.ReadAll(f)
}

func storeQueueRemoveRegularNoSymlink(dir, name string) error {
	exists, err := storeQueueCheckDirNoSymlink(dir)
	if err != nil || !exists {
		return err
	}
	path := filepath.Join(filepath.Clean(dir), name)
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to remove symlink %q", path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("refusing to remove non-regular file %q", path)
	}
	return os.Remove(path)
}
