package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	retentionMaxBytes          int64 = 200 << 20
	retentionLogMaxBytes       int64 = 20 << 20
	retentionLogSegmentBytes   int64 = 2 << 20
	retentionWriteTriggerBytes int64 = 16 << 20
	retentionArtifactTTL             = 7 * 24 * time.Hour
	retentionHistoryTTL              = 90 * 24 * time.Hour
	retentionCollectInterval         = time.Hour
	retentionStatsFile               = "stats.json"
	retentionStateFile               = "gc.json"
	retentionLogActiveFile           = "relay.log"
	retentionLogTimeLayout           = "20060102T150405.000000000Z"
)

var retentionLogSeq atomic.Uint64

type retentionState struct {
	LastGC           time.Time `json:"last_gc"`
	LastBytes        int64     `json:"last_bytes"`
	PendingBytes     int64     `json:"pending_bytes"`
	LastWrittenBytes int64     `json:"last_written_bytes,omitempty"`
}

type retentionStats struct {
	Updated      time.Time                       `json:"updated"`
	LastID       string                          `json:"last_id,omitempty"`
	WrittenBytes int64                           `json:"written_bytes,omitempty"`
	Models       map[string]*retentionModelStats `json:"models"`
}

type retentionModelStats struct {
	Total        int64 `json:"total"`
	Succeeded    int64 `json:"succeeded"`
	DurationMS   int64 `json:"duration_ms"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
	UsageKnown   int64 `json:"usage_known"`
	UsageUnknown int64 `json:"usage_unknown"`
}

type retentionLogEntry struct {
	Time         time.Time `json:"ts"`
	ID           string    `json:"id,omitempty"`
	State        string    `json:"state"`
	Model        string    `json:"model"`
	Kind         string    `json:"kind,omitempty"`
	Demo         bool      `json:"demo,omitempty"`
	Cancel       bool      `json:"cancel,omitempty"`
	DurationMS   int64     `json:"duration_ms"`
	InputTokens  int64     `json:"input_tokens,omitempty"`
	OutputTokens int64     `json:"output_tokens,omitempty"`
	TotalTokens  int64     `json:"total_tokens,omitempty"`
	UsageKnown   bool      `json:"usage_known"`
}

type retentionJobMeta struct {
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	Request struct {
		Depends []string `json:"depends"`
	} `json:"request"`
}

type retentionJobFile struct {
	id      string
	name    string
	size    int64
	ts      time.Time
	state   string
	depends []string
}

type retentionLogFile struct {
	name    string
	size    int64
	modTime time.Time
}

func storeCollect(home string, active []Job, now time.Time, force bool) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("retention: empty home")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if force {
		return storeCollectLimit(home, active, now, retentionMaxBytes)
	}
	shouldRun, err := retentionShouldCollect(home, now, retentionMaxBytes)
	if err != nil || !shouldRun {
		return err
	}
	return storeCollectLimit(home, active, now, retentionMaxBytes)
}

func storeCollectLimit(home string, active []Job, now time.Time, limit int64) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("retention: empty home")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if limit <= 0 {
		limit = retentionMaxBytes
	}
	cleanHome := filepath.Clean(home)
	root, exists, err := retentionOpenHome(cleanHome, false)
	if err != nil || !exists {
		return err
	}
	defer root.Close()

	if fi, err := root.Lstat("tmp"); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("retention: symlink not allowed")
	}
	var errs []error
	if err := cleanRelayTemps(cleanHome); err != nil {
		errs = append(errs, err)
	}
	if err := cleanRelayAtomicTemps(cleanHome, now); err != nil {
		errs = append(errs, err)
	}

	var lastWrittenBytes int64
	var stats retentionStats
	statsOK, statsErr := retentionReadJSON(root, retentionStatsFile, &stats)
	if statsErr != nil {
		if !statsOK {
			errs = append(errs, statsErr)
		}
	} else if statsOK && stats.WrittenBytes > 0 {
		lastWrittenBytes = stats.WrittenBytes
	}

	activeIDs := make(map[string]struct{}, len(active))
	depIDs := make(map[string]struct{})
	for _, j := range active {
		if queueValidID(j.ID) {
			activeIDs[j.ID] = struct{}{}
		}
		for _, dep := range j.Request.Depends {
			if queueValidID(dep) {
				depIDs[dep] = struct{}{}
			}
		}
	}

	artifacts, err := retentionScanJobs(root, "artifacts")
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	histories, err := retentionScanJobs(root, "history")
	if err != nil {
		return errors.Join(append(errs, err)...)
	}

	histByID := make(map[string]retentionJobFile, len(histories))
	for _, h := range histories {
		histByID[h.id] = h
	}
	protectedHistory := make(map[string]struct{}, len(activeIDs)+len(depIDs))
	for id := range activeIDs {
		protectedHistory[id] = struct{}{}
	}
	queue := make([]string, 0, len(depIDs))
	for id := range depIDs {
		if _, seen := protectedHistory[id]; !seen {
			protectedHistory[id] = struct{}{}
			queue = append(queue, id)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if h, ok := histByID[cur]; ok {
			for _, dep := range h.depends {
				if !queueValidID(dep) {
					continue
				}
				if _, seen := protectedHistory[dep]; !seen {
					protectedHistory[dep] = struct{}{}
					queue = append(queue, dep)
				}
			}
		}
	}

	logs, logBytes, err := retentionTrimLogs(root, retentionLogMaxBytes)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}

	keptArtifacts := make([]retentionJobFile, 0, len(artifacts))
	for _, a := range artifacts {
		_, isActive := activeIDs[a.id]
		if !isActive && retentionIsTerminal(a.state) && now.Sub(a.ts) >= retentionArtifactTTL {
			if err := root.Remove("artifacts/" + a.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
				keptArtifacts = append(keptArtifacts, a)
			}
			continue
		}
		keptArtifacts = append(keptArtifacts, a)
	}

	keptHistories := make([]retentionJobFile, 0, len(histories))
	for _, h := range histories {
		_, isProtected := protectedHistory[h.id]
		if !isProtected && retentionIsTerminal(h.state) && now.Sub(h.ts) >= retentionHistoryTTL {
			if err := root.Remove("history/" + h.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
				keptHistories = append(keptHistories, h)
			}
			continue
		}
		keptHistories = append(keptHistories, h)
	}

	var latestCompleted retentionJobFile
	hasLatest := false
	for _, a := range keptArtifacts {
		if _, isActive := activeIDs[a.id]; isActive || !retentionIsTerminal(a.state) {
			continue
		}
		if !hasLatest || a.ts.After(latestCompleted.ts) || (a.ts.Equal(latestCompleted.ts) && a.id > latestCompleted.id) {
			latestCompleted = a
			hasLatest = true
		}
	}
	latestID := ""
	if hasLatest {
		latestID = latestCompleted.id
	}

	totalBytes := logBytes
	for _, a := range keptArtifacts {
		totalBytes += a.size
	}
	for _, h := range keptHistories {
		totalBytes += h.size
	}

	if totalBytes > limit {
		slices.SortFunc(keptArtifacts, retentionCompareJobOldest)
		for _, a := range keptArtifacts {
			if totalBytes <= limit {
				break
			}
			if _, isActive := activeIDs[a.id]; isActive || !retentionIsTerminal(a.state) || a.id == latestID {
				continue
			}
			if err := root.Remove("artifacts/" + a.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
			totalBytes -= a.size
		}
	}

	if totalBytes > limit {
		slices.SortFunc(keptHistories, retentionCompareJobOldest)
		for _, h := range keptHistories {
			if totalBytes <= limit {
				break
			}
			if _, isProtected := protectedHistory[h.id]; isProtected || !retentionIsTerminal(h.state) || h.id == latestID {
				continue
			}
			if err := root.Remove("history/" + h.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
			totalBytes -= h.size
		}
	}

	if totalBytes > limit {
		slices.SortFunc(logs, retentionCompareLogOldest)
		for _, lf := range logs {
			if totalBytes <= limit {
				break
			}
			if lf.name == retentionLogActiveFile {
				continue
			}
			if err := root.Remove("logs/" + lf.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
			totalBytes -= lf.size
		}
	}

	if err := retentionCheckWriteTarget(root, retentionStateFile); err != nil {
		errs = append(errs, err)
	} else {
		st := retentionState{
			LastGC:           now.UTC(),
			LastBytes:        max(totalBytes, 0),
			PendingBytes:     0,
			LastWrittenBytes: lastWrittenBytes,
		}
		if err := storeAtomic(filepath.Join(cleanHome, retentionStateFile), st); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func storeRecord(home string, j Job) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("retention: empty home")
	}
	cleanHome := filepath.Clean(home)
	root, _, err := retentionOpenHome(cleanHome, true)
	if err != nil {
		return err
	}
	defer root.Close()

	ts := j.Updated
	if ts.IsZero() {
		ts = j.Created
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}

	model := retentionSanitizeModel(j.Model)

	var durMS int64
	if !j.Created.IsZero() && !j.Updated.IsZero() && j.Updated.After(j.Created) {
		durMS = j.Updated.Sub(j.Created).Milliseconds()
	}

	var inTok, outTok, totTok int64
	usageKnown := j.Usage != nil
	if usageKnown {
		inTok = max(j.Usage.Input, 0)
		outTok = max(j.Usage.Output, 0)
		totTok = max(j.Usage.Total, 0)
		if totTok == 0 && (inTok > 0 || outTok > 0) {
			totTok = inTok + outTok
		}
	}

	jobID := ""
	if queueValidID(j.ID) {
		jobID = j.ID
	}

	entry := retentionLogEntry{
		Time:         ts,
		ID:           jobID,
		State:        retentionSanitizeState(j.State),
		Model:        model,
		Kind:         retentionSanitizeToken(j.Request.Kind, 64),
		Demo:         j.Request.Demo,
		Cancel:       j.Cancel,
		DurationMS:   durMS,
		InputTokens:  inTok,
		OutputTokens: outTok,
		TotalTokens:  totTok,
		UsageKnown:   usageKnown,
	}
	logLine, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	logLine = append(logLine, '\n')

	delta := retentionRecordDiskBytes(root, j) + int64(len(logLine))
	recorded, err := retentionUpdateStats(cleanHome, root, jobID, ts, model, j.State, durMS, inTok, outTok, totTok, usageKnown, delta)
	if err != nil || !recorded {
		return err
	}

	_, err = retentionAppendLogLine(root, logLine)
	return err
}

func retentionOpenHome(home string, create bool) (*os.Root, bool, error) {
	fi, err := os.Lstat(home)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
		if !create {
			return nil, false, nil
		}
		if err := os.MkdirAll(home, 0o700); err != nil {
			return nil, false, err
		}
		fi, err = os.Lstat(home)
		if err != nil {
			return nil, false, err
		}
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("retention: symlink not allowed")
	}
	if !fi.IsDir() {
		return nil, false, errors.New("retention: home is not a directory")
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, false, err
	}
	return root, true, nil
}

func retentionReadJSON(root *os.Root, rel string, dst any) (bool, error) {
	fi, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, errors.New("retention: symlink not allowed")
	}
	if !fi.Mode().IsRegular() {
		return false, errors.New("retention: not a regular file")
	}
	f, err := root.Open(rel)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if err := json.NewDecoder(f).Decode(dst); err != nil {
		return true, err
	}
	return true, nil
}

func retentionCheckWriteTarget(root *os.Root, rel string) error {
	fi, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("retention: symlink not allowed")
	}
	if !fi.Mode().IsRegular() {
		return errors.New("retention: not a regular file")
	}
	return nil
}

func retentionShouldCollect(home string, now time.Time, limit int64) (bool, error) {
	root, exists, err := retentionOpenHome(filepath.Clean(home), false)
	if err != nil || !exists {
		return false, err
	}
	defer root.Close()

	var st retentionState
	ok, err := retentionReadJSON(root, retentionStateFile, &st)
	if err != nil {
		if !ok {
			return false, err
		}
		return true, nil
	}
	if !ok || st.LastGC.IsZero() {
		return true, nil
	}
	if st.PendingBytes < 0 || st.LastWrittenBytes < 0 {
		return true, nil
	}

	var stats retentionStats
	statsOK, err := retentionReadJSON(root, retentionStatsFile, &stats)
	if err != nil && !statsOK {
		return false, err
	}
	var writtenBytes int64
	if err == nil && statsOK && stats.WrittenBytes > 0 {
		writtenBytes = stats.WrittenBytes
	}
	if writtenBytes < st.LastWrittenBytes {
		return true, nil
	}
	writtenDelta := writtenBytes - st.LastWrittenBytes
	pendingBytes := st.PendingBytes
	if writtenDelta > math.MaxInt64-pendingBytes {
		pendingBytes = math.MaxInt64
	} else {
		pendingBytes += writtenDelta
	}

	interval := retentionCollectInterval
	writeLimit := retentionWriteTriggerBytes
	if limit > 0 {
		lastBytes := max(st.LastBytes, 0)
		if pendingBytes > 0 && (lastBytes > limit || pendingBytes > limit-lastBytes) {
			return true, nil
		}
		if lastBytes >= limit*80/100 {
			headroom := max(limit-lastBytes, 0)
			minTrigger := int64(1 << 20)
			if lastBytes >= limit*95/100 {
				minTrigger = 256 << 10
			}
			writeLimit = min(writeLimit, max(headroom/2, minTrigger))
			if lastBytes >= limit*90/100 {
				interval = 5 * time.Minute
			} else {
				interval = 15 * time.Minute
			}
		}
	}
	if now.Sub(st.LastGC) >= interval {
		return true, nil
	}
	if pendingBytes >= writeLimit {
		return true, nil
	}
	return false, nil
}

func retentionUpdateStats(home string, root *os.Root, jobID string, ts time.Time, model, state string, durMS, inTok, outTok, totTok int64, usageKnown bool, writtenDelta int64) (bool, error) {
	var st retentionStats
	if _, err := retentionReadJSON(root, retentionStatsFile, &st); err != nil {
		return false, err
	}
	if jobID != "" && st.LastID == jobID {
		return false, nil
	}
	if st.Models == nil {
		st.Models = make(map[string]*retentionModelStats)
	}
	ms := st.Models[model]
	if ms == nil {
		ms = &retentionModelStats{}
		st.Models[model] = ms
	}
	ms.Total++
	if retentionIsSuccess(state) {
		ms.Succeeded++
	}
	ms.DurationMS += durMS
	if usageKnown {
		ms.InputTokens += inTok
		ms.OutputTokens += outTok
		ms.TotalTokens += totTok
		ms.UsageKnown++
	} else {
		ms.UsageUnknown++
	}
	if writtenDelta > 0 {
		if st.WrittenBytes < 0 {
			st.WrittenBytes = writtenDelta
		} else if st.WrittenBytes > math.MaxInt64-writtenDelta {
			st.WrittenBytes = math.MaxInt64
		} else {
			st.WrittenBytes += writtenDelta
		}
	}
	st.Updated = ts
	st.LastID = jobID
	if err := retentionCheckWriteTarget(root, retentionStatsFile); err != nil {
		return false, err
	}
	if err := storeAtomic(filepath.Join(home, retentionStatsFile), st); err != nil {
		return false, err
	}
	return true, nil
}

func retentionAppendLogLine(root *os.Root, line []byte) (int64, error) {
	fi, err := root.Lstat("logs")
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
		if err := root.Mkdir("logs", 0o700); err != nil {
			return 0, err
		}
	} else {
		if fi.Mode()&os.ModeSymlink != 0 {
			return 0, errors.New("retention: symlink not allowed")
		}
		if !fi.IsDir() {
			return 0, errors.New("retention: logs is not a directory")
		}
	}

	activeRel := "logs/" + retentionLogActiveFile
	if fi, err := root.Lstat(activeRel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return 0, errors.New("retention: symlink not allowed")
		}
		if !fi.Mode().IsRegular() {
			return 0, errors.New("retention: log file is not regular")
		}
		if fi.Size() > 0 && fi.Size()+int64(len(line)) > retentionLogSegmentBytes {
			rotatedRel, err := retentionNextRotatedLog(root)
			if err != nil {
				return 0, err
			}
			if err := root.Rename(activeRel, rotatedRel); err != nil {
				return 0, err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}

	f, err := root.OpenFile(activeRel, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	n, writeErr := f.Write(line)
	closeErr := f.Close()
	if writeErr != nil {
		return int64(n), writeErr
	}
	if closeErr != nil {
		return int64(n), closeErr
	}

	if _, _, err := retentionTrimLogs(root, retentionLogMaxBytes); err != nil {
		return int64(n), err
	}
	return int64(n), nil
}

func retentionNextRotatedLog(root *os.Root) (string, error) {
	stamp := time.Now().UTC().Format(retentionLogTimeLayout)
	for range 1000 {
		seq := retentionLogSeq.Add(1)
		rel := fmt.Sprintf("logs/relay-%s-%06d.log", stamp, seq)
		if _, err := root.Lstat(rel); errors.Is(err, os.ErrNotExist) {
			return rel, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errors.New("retention: unable to allocate rotated log name")
}

func retentionScanJobs(root *os.Root, sub string) ([]retentionJobFile, error) {
	fi, err := root.Lstat(sub)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("retention: symlink not allowed")
	}
	if !fi.IsDir() {
		return nil, errors.New("retention: not a directory")
	}

	dir, err := root.Open(sub)
	if err != nil {
		return nil, err
	}
	entries, readErr := dir.ReadDir(-1)
	closeErr := dir.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}

	var out []retentionJobFile
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !queueValidID(id) {
			continue
		}
		rel := sub + "/" + name
		info, err := root.Lstat(rel)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		var meta retentionJobMeta
		f, err := root.Open(rel)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		decErr := json.NewDecoder(f).Decode(&meta)
		_ = f.Close()
		if decErr != nil || meta.ID != id || !retentionIsValidState(meta.State) {
			continue
		}
		ts := meta.Updated
		if ts.IsZero() {
			ts = meta.Created
		}
		if ts.IsZero() {
			ts = info.ModTime()
		}
		out = append(out, retentionJobFile{
			id:      id,
			name:    name,
			size:    info.Size(),
			ts:      ts,
			state:   meta.State,
			depends: meta.Request.Depends,
		})
	}
	return out, nil
}

func retentionTrimLogs(root *os.Root, maxBytes int64) ([]retentionLogFile, int64, error) {
	fi, err := root.Lstat("logs")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, 0, errors.New("retention: symlink not allowed")
	}
	if !fi.IsDir() {
		return nil, 0, errors.New("retention: logs is not a directory")
	}

	dir, err := root.Open("logs")
	if err != nil {
		return nil, 0, err
	}
	entries, readErr := dir.ReadDir(-1)
	closeErr := dir.Close()
	if readErr != nil {
		return nil, 0, readErr
	}
	if closeErr != nil {
		return nil, 0, closeErr
	}

	var files []retentionLogFile
	var total int64
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if !retentionIsOwnLog(name) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, 0, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, retentionLogFile{
			name:    name,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		total += info.Size()
	}

	if total <= maxBytes {
		return files, total, nil
	}

	slices.SortFunc(files, retentionCompareLogOldest)
	kept := make([]retentionLogFile, 0, len(files))
	for _, lf := range files {
		if total > maxBytes && lf.name != retentionLogActiveFile {
			if err := root.Remove("logs/" + lf.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, 0, err
			}
			total -= lf.size
			continue
		}
		kept = append(kept, lf)
	}

	if total > maxBytes {
		final := make([]retentionLogFile, 0, len(kept))
		for _, lf := range kept {
			if total > maxBytes && lf.name == retentionLogActiveFile {
				if err := root.Remove("logs/" + lf.name); err != nil && !errors.Is(err, os.ErrNotExist) {
					return nil, 0, err
				}
				total -= lf.size
				continue
			}
			final = append(final, lf)
		}
		kept = final
	}

	return kept, max(total, 0), nil
}

func retentionIsValidState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "queued", "running", "succeeded", "failed", "blocked", "interrupted", "canceled":
		return true
	default:
		return false
	}
}

func retentionIsTerminal(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "succeeded", "failed", "blocked", "interrupted", "canceled":
		return true
	default:
		return false
	}
}

func retentionIsSuccess(state string) bool {
	return strings.ToLower(strings.TrimSpace(state)) == "succeeded"
}

func retentionIsOwnLog(name string) bool {
	if name == retentionLogActiveFile {
		return true
	}
	const prefix = "relay-"
	const suffix = ".log"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) || len(name) <= len(prefix)+len(suffix) {
		return false
	}
	body := name[len(prefix) : len(name)-len(suffix)]
	stamp, seq, ok := strings.Cut(body, "-")
	if !ok || len(stamp) != len(retentionLogTimeLayout) || len(seq) < 6 {
		return false
	}
	t, err := time.Parse(retentionLogTimeLayout, stamp)
	if err != nil || t.UTC().Format(retentionLogTimeLayout) != stamp {
		return false
	}
	for i := 0; i < len(seq); i++ {
		if seq[i] < '0' || seq[i] > '9' {
			return false
		}
	}
	return true
}

func retentionRecordDiskBytes(root *os.Root, j Job) int64 {
	if queueValidID(j.ID) {
		histSize, hasHist := retentionRegularFileSize(root, "history/"+j.ID+".json")
		artSize, hasArt := retentionRegularFileSize(root, "artifacts/"+j.ID+".json")
		if hasHist && hasArt {
			return histSize + artSize
		}
		if hasArt {
			return artSize + int64(len(j.Request.Prompt)+len(j.Message)) + 512
		}
		if hasHist {
			return histSize
		}
	}
	return int64(len(j.Request.Prompt)+len(j.Output)+len(j.Message)) + 512
}

func retentionRegularFileSize(root *os.Root, rel string) (int64, bool) {
	fi, err := root.Lstat(rel)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return 0, false
	}
	return fi.Size(), true
}

func retentionSanitizeModel(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 128 || strings.Contains(s, "..") {
		return "unknown"
	}
	if s[0] == '/' || s[len(s)-1] == '/' {
		return "unknown"
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == ':' || c == '/' {
			continue
		}
		return "unknown"
	}
	return s
}

func retentionSanitizeToken(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxLen))
	for i := 0; i < len(s) && b.Len() < maxLen; i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			continue
		}
		b.WriteByte(c)
	}
	return strings.TrimSpace(b.String())
}

func retentionSanitizeState(s string) string {
	s = strings.ToLower(retentionSanitizeToken(s, 32))
	if s == "" {
		return "unknown"
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return "unknown"
	}
	return s
}

func retentionCompareJobOldest(a, b retentionJobFile) int {
	if c := a.ts.Compare(b.ts); c != 0 {
		return c
	}
	return strings.Compare(a.id, b.id)
}

func retentionCompareLogOldest(a, b retentionLogFile) int {
	if c := a.modTime.Compare(b.modTime); c != 0 {
		return c
	}
	return strings.Compare(a.name, b.name)
}
