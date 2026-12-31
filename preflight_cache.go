package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"
)

type preflightEntry struct {
	data    []byte
	expires time.Time
}

var discovery struct {
	sync.Mutex
	generation uint64
	items      map[[32]byte]preflightEntry
}

func invalidatePreflight() {
	discovery.Lock()
	defer discovery.Unlock()
	discovery.generation++
	clear(discovery.items)
}
func cachedQuery(ctx context.Context, key string, run func(context.Context) ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := environmentKey(key)
	discovery.Lock()
	gen := discovery.generation
	e := discovery.items[id]
	discovery.Unlock()
	if time.Now().Before(e.expires) {
		return bytes.Clone(e.data), nil
	}
	return shareQuery(ctx, fmt.Sprintf("%x/%d", id, gen), func(ctx context.Context) ([]byte, error) {
		discovery.Lock()
		cached := discovery.items[id]
		discovery.Unlock()
		if time.Now().Before(cached.expires) {
			return bytes.Clone(cached.data), nil
		}
		start := time.Now()
		data, err := run(ctx)
		if err != nil {
			return nil, err
		}
		ttl := 5 * time.Minute
		if key == "usage\x00--json" {
			rem, _, err := providerUsageFor(data, "")
			if err != nil || rem <= 0.25 {
				return data, nil
			}
			ttl = 15 * time.Second
		} else if key != "models" || len(providerParseModels(data)) == 0 {
			return data, nil
		}
		discovery.Lock()
		defer discovery.Unlock()
		if gen == discovery.generation && ctx.Err() == nil && len(data) <= providerMaxQueryOutput {
			if len(discovery.items) >= 16 || discovery.items == nil {
				discovery.items = make(map[[32]byte]preflightEntry)
			}
			if key == "models" {
				inventoryUpdate(id, data, start)
			}
			discovery.items[id] = preflightEntry{bytes.Clone(data), start.Add(ttl)}
		}
		return data, nil
	})
}

func environmentKey(key string) [32]byte {
	env := os.Environ()
	sort.Strings(env)
	h := sha256.New()
	for _, v := range env {
		h.Write([]byte(v + "\x00"))
	}
	h.Write([]byte(key))
	return [32]byte(h.Sum(nil))
}
