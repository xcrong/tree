// TODO(legacy-migration): 存量迁移过渡代码，自版本 2026.12.25.3 上线、最多保留 3 个 release（第 3 个后续
// release 发布后删除）；到期后按下面删除清单整体删干净（清单已按 grep 核对非测试调用方）。
// 删除清单：
// ① 本文件 state_migrate.go；state_store.go OpenStateStore 中的
// `if !migrated { s.migrateLegacy(dir) }` 调用点及 metaLegacyMigratedAt /
// metaLegacyMigratedFrom / legacyMigrationRelease 常量、legacyMigrated 方法。
// ② 仅迁移/测试用（无生产调用方）、到期可删：store.go 的 LoadAll（仅单测）、
// 零调用方的包级 legacy LoadAllMeta(dir) 与 LoadBranches(dir, ...)（非 StateStore 方法），
// 以及只被它们/迁移用到的 loadAll、loadHeader、readBranchFile；写侧零生产调用的
// SaveThreadMeta / SaveSubThreadMeta / SaveBranch（连带只服务它们的 saveMeta）；
// comment_store.go 的 LoadComments（只剩迁移 state_migrate.go + 单测）与 SaveComments（只剩单测）。
// ③ 仍被生产路径使用、不可删：store.go 的 DeleteThreadDir（engine 删目录级联）、
// DeleteBranchFile（engine/branches.go 删 Branch 文件）、AppendThreadMessages
// （engine/persist.go 追消息）、LoadThreadMessages + readThreadMessages（engine/loop.go 读流）、
// CountThreadMessages + countThreadMessages（engine/persist.go 计数）、EnsureThreadFile
// （engine/persist.go）、threadDir/ThreadArtifactDir；cleanBranchFile（state_store.go 的
// StateStore.LoadBranches 用）、cleanThreadChildren（StateStore.LoadAllMeta 用）、
// sortComments（StateStore.Apply / LoadComments 用）。
// 迁移不删不改 legacy 文件（回滚=删 tree.db 即可），之后的写入只进 DB。
package domain

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"go.etcd.io/bbolt"
)

const (
	migrateBatchSize       = 200
	legacyMigrationRelease = "2026.12.25.3"
)

type migrateRow struct {
	header   threadHeader
	big      ThreadBig
	comments []Comment
}

// migrateLegacy 分批导入 legacy 布局；完成标记在最后单独事务写入，
// 中途崩溃不会留下「半迁移却被当作已完成」的库（下次 Open 清桶重来）。
func (s *StateStore) migrateLegacy(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("扫 legacy 目录失败: %w", err)
	}
	var rows []migrateRow
	var branchFiles []branchFile
	// highWater 按 legacy 目录名计（含被跳过的坏目录）：跳过的 th_* 目录仍留盘，
	// 新 ID 复用该号会把消息追加进孤儿目录的历史，与复用已删线程同源，故一并记进高水位。
	highWater := -1
	for _, e := range entries {
		name := e.Name()
		switch {
		case e.IsDir() && strings.HasPrefix(name, "th_"):
			if n, ok := ThreadNum(name); ok && n > highWater {
				highWater = n
			}
			h, ok := loadHeader(dir, name)
			if !ok {
				continue
			}
			count := h.MessageCount
			if count == 0 {
				count, err = countThreadMessages(threadDir(dir, name), name)
				if err != nil {
					slog.Warn("Thread 消息流计数失败，整目录跳过", "thread", name, "err", err.Error())
					continue
				}
			}
			h.MessageCount = count
			// 新布局：大字段与队列明细都进 thread_big，轻头只留计数（lightHeader 按数组派生计数）。
			row := migrateRow{
				header: lightHeader(h),
				big:    bigOfHeader(h),
			}
			cs, cerr := LoadComments(dir, name)
			if cerr != nil {
				slog.Warn("Thread 评论损坏按空迁移", "thread", name, "err", cerr.Error())
			} else if len(cs) > 0 {
				row.comments = cs
			}
			rows = append(rows, row)
		case !e.IsDir() && strings.HasPrefix(name, "br_"):
			if bf, ok := readBranchFile(dir, name); ok {
				branchFiles = append(branchFiles, bf)
			}
		}
	}

	// present/owners 与 engine.LoadThreads 同口径：全量导入 id（含归档与 SubThread），
	// 既剪缺盘 dangling 边，也剪跨 Branch 改挂后的残留。
	present := make(map[string]bool, len(rows))
	owners := make(map[string]string, len(rows))
	for i := range rows {
		h := rows[i].header
		present[h.ID] = true
		owners[h.ID] = h.BranchID
	}

	if err := s.clearStateBuckets(); err != nil {
		return err
	}
	for start := 0; start < len(rows); start += migrateBatchSize {
		end := min(start+migrateBatchSize, len(rows))
		if err := s.writeMigrateRows(rows[start:end]); err != nil {
			return err
		}
	}
	for start := 0; start < len(branchFiles); start += migrateBatchSize {
		end := min(start+migrateBatchSize, len(branchFiles))
		if err := s.writeMigrateBranches(branchFiles[start:end], present, owners); err != nil {
			return err
		}
	}
	for i := range rows {
		if n, ok := ThreadNum(rows[i].header.ID); ok && n > highWater {
			highWater = n
		}
	}
	return s.markLegacyMigrated(highWater)
}

func (s *StateStore) clearStateBuckets() error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		for _, name := range [][]byte{bucketThreads, bucketThreadBig, bucketBranches, bucketComments} {
			if tx.Bucket(name) != nil {
				if err := tx.DeleteBucket(name); err != nil {
					return fmt.Errorf("清空状态桶 %s 失败: %w", name, err)
				}
			}
			if _, err := tx.CreateBucket(name); err != nil {
				return fmt.Errorf("重建状态桶 %s 失败: %w", name, err)
			}
		}
		return nil
	})
}

func (s *StateStore) writeMigrateRows(rows []migrateRow) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		bThreads := tx.Bucket(bucketThreads)
		bBig := tx.Bucket(bucketThreadBig)
		bComments := tx.Bucket(bucketComments)
		for i := range rows {
			key := []byte(rows[i].header.ID)
			hraw, err := json.Marshal(rows[i].header)
			if err != nil {
				return fmt.Errorf("Thread %s 轻头编码失败: %w", key, err)
			}
			bigraw, err := json.Marshal(rows[i].big)
			if err != nil {
				return fmt.Errorf("Thread %s 大字段编码失败: %w", key, err)
			}
			if err := bThreads.Put(key, hraw); err != nil {
				return err
			}
			if err := bBig.Put(key, bigraw); err != nil {
				return err
			}
			if len(rows[i].comments) > 0 {
				craw, err := json.Marshal(rows[i].comments)
				if err != nil {
					return fmt.Errorf("Thread %s 评论编码失败: %w", key, err)
				}
				if err := bComments.Put(key, craw); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *StateStore) writeMigrateBranches(bfs []branchFile, present map[string]bool, owners map[string]string) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket(bucketBranches)
		for i := range bfs {
			br := cleanBranchFile(bfs[i], present, owners)
			raw, err := json.Marshal(branchFileOf(br))
			if err != nil {
				return fmt.Errorf("Branch %s 编码失败: %w", br.ID, err)
			}
			if err := b.Put([]byte(br.ID), raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *StateStore) markLegacyMigrated(highWater int) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		// 迁移导入的行不经 Apply，高水位在完成标记同一事务里补上（同事务 ⇒ 不会只完成一半）。
		if err := bumpIDHighWater(meta, highWater); err != nil {
			return fmt.Errorf("写线程 ID 高水位失败: %w", err)
		}
		for k, v := range map[string]string{
			metaSchemaVersion:      strconv.Itoa(stateSchemaVersion),
			metaLegacyMigratedAt:   time.Now().UTC().Format(time.RFC3339Nano),
			metaLegacyMigratedFrom: legacyMigrationRelease,
		} {
			if err := meta.Put([]byte(k), []byte(v)); err != nil {
				return err
			}
		}
		return nil
	})
}
