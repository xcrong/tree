package domain

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"go.etcd.io/bbolt"
)

// super_store.go：Super Tree 的长期记忆与日历条目在状态库的落盘形态。
// 两桶都是「键=条目 ID、值=JSON」的扁平表，条数有硬上限（engine 层校验并响亮拒绝），
// 全量读回内存排序即可，不做索引。上限与语义校验（长度/重复周期/时间格式）在 engine，
// 这里只管存取与计数，避免两处各写一份口径。

// SuperMemoryEntry 是一条长期记忆：Text 是事实/偏好原文，时间供排序与展示。
type SuperMemoryEntry struct {
	ID        string
	Text      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// SuperCalendarEntry 是一条日历提醒：At 为到期时刻，Repeat 取 ""|daily|weekly。
type SuperCalendarEntry struct {
	ID     string
	At     time.Time
	Text   string
	Repeat string
}

// superBucket 取桶并容忍旧库缺桶（ensureBuckets 已建，此处兜底只读路径的 nil）。
func superBucket(tx *bbolt.Tx, name []byte) *bbolt.Bucket {
	return tx.Bucket(name)
}

// ListSuperMemory 全量读记忆条目（CreatedAt 升序，同刻按 ID 稳定序）。
func (s *StateStore) ListSuperMemory() ([]SuperMemoryEntry, error) {
	var out []SuperMemoryEntry
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := superBucket(tx, bucketSuperMemory)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			var e SuperMemoryEntry
			if err := json.Unmarshal(v, &e); err != nil {
				return fmt.Errorf("super_memory 条目 %s 损坏: %w", k, err)
			}
			out = append(out, e)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// PutSuperMemory 写入/覆盖一条记忆（ID 由调用方生成）。
func (s *StateStore) PutSuperMemory(e SuperMemoryEntry) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(bucketSuperMemory)
		if err != nil {
			return err
		}
		return b.Put([]byte(e.ID), raw)
	})
}

// DeleteSuperMemory 删一条记忆，回是否真删到（不存在回 false 不报错）。
func (s *StateStore) DeleteSuperMemory(id string) (bool, error) {
	deleted := false
	err := s.db.Update(func(tx *bbolt.Tx) error {
		b := superBucket(tx, bucketSuperMemory)
		if b == nil || b.Get([]byte(id)) == nil {
			return nil
		}
		deleted = true
		return b.Delete([]byte(id))
	})
	return deleted, err
}

// ListSuperCalendar 全量读日历条目（At 升序，同刻按 ID 稳定序）。
func (s *StateStore) ListSuperCalendar() ([]SuperCalendarEntry, error) {
	var out []SuperCalendarEntry
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := superBucket(tx, bucketSuperCalendar)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			var e SuperCalendarEntry
			if err := json.Unmarshal(v, &e); err != nil {
				return fmt.Errorf("super_calendar 条目 %s 损坏: %w", k, err)
			}
			out = append(out, e)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// PutSuperCalendar 写入/覆盖一条日历条目（到期顺延也走这里覆盖 At）。
func (s *StateStore) PutSuperCalendar(e SuperCalendarEntry) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(bucketSuperCalendar)
		if err != nil {
			return err
		}
		return b.Put([]byte(e.ID), raw)
	})
}

// DeleteSuperCalendar 删一条日历条目，回是否真删到。
func (s *StateStore) DeleteSuperCalendar(id string) (bool, error) {
	deleted := false
	err := s.db.Update(func(tx *bbolt.Tx) error {
		b := superBucket(tx, bucketSuperCalendar)
		if b == nil || b.Get([]byte(id)) == nil {
			return nil
		}
		deleted = true
		return b.Delete([]byte(id))
	})
	return deleted, err
}
