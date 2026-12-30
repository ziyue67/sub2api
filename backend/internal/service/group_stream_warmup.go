package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"
)

type GroupStreamWarmup struct {
	Mode        string  `json:"mode"`
	ResponsesMS int     `json:"responses_ms"`
	ChatMS      int     `json:"chat_ms"`
	AccountIDs  []int64 `json:"account_ids"`
}

func (p GroupStreamWarmup) Valid() bool {
	valid := func(ms int) bool { return ms == 0 || (ms >= 350 && ms <= 30000) }
	if p.Mode != "inherit" && p.Mode != "on" && p.Mode != "off" {
		return false
	}
	if !valid(p.ResponsesMS) || !valid(p.ChatMS) || (p.Mode == "on" && p.ResponsesMS == 0 && p.ChatMS == 0) || len(p.AccountIDs) > 100 {
		return false
	}
	seen := make(map[int64]bool)
	for _, id := range p.AccountIDs {
		if id <= 0 || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

type warmupEntry struct {
	sync.Mutex
	policy  GroupStreamWarmup
	expires time.Time
}

// Keep the warm path local. Serialize reads and writes per group so an older
// in-flight read cannot repopulate the cache after a successful update.
func (s *SettingService) groupWarmup(ctx context.Context, id int64, update *GroupStreamWarmup) (GroupStreamWarmup, error) {
	if id <= 0 || s == nil || s.settingRepo == nil {
		return GroupStreamWarmup{}, errors.New("group warmup settings unavailable")
	}
	value, ok := s.streamWarmupGroups.Load(id)
	if !ok {
		value, _ = s.streamWarmupGroups.LoadOrStore(id, &warmupEntry{})
	}
	entry, ok := value.(*warmupEntry)
	if !ok || entry == nil {
		return GroupStreamWarmup{}, errors.New("invalid group warmup cache entry")
	}
	entry.Lock()
	defer entry.Unlock()
	if update == nil && time.Now().Before(entry.expires) {
		return entry.policy, nil
	}
	key := "group_stream_warmup_" + strconv.FormatInt(id, 10)
	p := GroupStreamWarmup{Mode: "inherit", ResponsesMS: 500, ChatMS: 500, AccountIDs: []int64{}}
	if update != nil {
		if !update.Valid() {
			return GroupStreamWarmup{}, errors.New("invalid group warmup policy")
		}
		p = *update
		raw, err := json.Marshal(p)
		if err != nil {
			return GroupStreamWarmup{}, err
		}
		if err = s.settingRepo.Set(ctx, key, string(raw)); err != nil {
			return GroupStreamWarmup{}, err
		}
	} else {
		readCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		raw, err := s.settingRepo.GetValue(readCtx, key)
		if err == nil {
			var stored GroupStreamWarmup
			if json.Unmarshal([]byte(raw), &stored) != nil || !stored.Valid() {
				return GroupStreamWarmup{}, errors.New("invalid stored warmup policy")
			}
			p = stored
		} else if !errors.Is(err, ErrSettingNotFound) {
			return GroupStreamWarmup{}, err
		}
	}
	entry.policy = p
	entry.expires = time.Now().Add(5 * time.Second)
	return p, nil
}

func (s *adminServiceImpl) GroupStreamWarmup(ctx context.Context, id int64, update *GroupStreamWarmup) (GroupStreamWarmup, error) {
	return s.settingService.groupWarmup(ctx, id, update)
}
