package domain

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"

	"go.etcd.io/bbolt"
)

// state_upgrade.go：bbolt 状态库布局升级（按 meta 桶的 schema_version 推进，幂等）。
// v1→v2：队列明细（WakeQueue/BgJobs/PendingSteer）从轻头行搬进 thread_big 行，轻头只留计数——
// 明细数组可以很大（PendingSteer 每条是整条 user 消息），留在轻头里每次轻头落盘都要整块重编码，
// LoadAllMeta 启动时还得对全部线程解码。
//
// 升级在单个写事务里完成：失败整体回滚、旧数据原样保留，下次 Open 重试（幂等）。
// 旧轻头里的数组先写进 thread_big，再从轻头抹掉，故事务中途失败也不会丢队列。
// 升级完成即把 schema_version 推进到 2（不再重试），故任何一行都不许「跳过不管」：
// 无法搬运的行必须先备份原字节再重建成自洽状态，见下方坏大字段分支。

// upgradeStateLayout 把旧布局的库升到当前版本；已是当前版本直接返回（热路径只多一次 View）。
func (s *StateStore) upgradeStateLayout() error {
	ver, err := s.schemaVersion()
	if err != nil {
		return err
	}
	if ver == stateSchemaVersion {
		return nil
	}
	if err := rejectNewerSchemaVersion(ver); err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		cur, err := schemaVersionOf(tx)
		if err != nil {
			return err
		}
		if cur == stateSchemaVersion {
			return nil
		}
		if err := rejectNewerSchemaVersion(cur); err != nil {
			return err
		}
		bThreads := tx.Bucket(bucketThreads)
		bBig := tx.Bucket(bucketThreadBig)
		// 先把行全读出来再改桶：bbolt 的 ForEach 期间改同一个桶，迭代结果不确定。
		type upgradeRow struct {
			key  []byte
			head threadHeader
		}
		var rows []upgradeRow
		// 高水位按行 key 算（Thread 与 SubThread 共用 th_ 序列、同在这一桶）：id_high_water 是
		// c41a784 才引入的，此前建的 v1 库可能压根没这键或水位低于行最大号。升级后若用户删掉
		// 最大号 Thread，Apply 的 delta 无 Thread → bumpIDHighWater(-1) 不动水位，重启 LoadThreads
		// 只按剩余行播种 idSeq → 新线程复用已删线程的号、消息追加进别人的流。故在此补齐。
		highWater := -1
		if ferr := bThreads.ForEach(func(k, v []byte) error {
			key := string(k)
			var h threadHeader
			if uerr := json.Unmarshal(v, &h); uerr != nil {
				return fmt.Errorf("状态库轻头行 %s 解码失败，布局升级中止: %w", key, uerr)
			}
			// 坏行一律返错中止（不跳过）：本事务末尾无条件把 schema_version 推到 2，跳过一行＝
			// 它永久停在 v1 形态且不再重试（即便运维后来修好该行，也仍带轻头数组、无 big 行，
			// 后续 save 会静默抹掉队列明细）。返错让整个升级事务回滚、库保持自洽 v1，坏行原字节
			// 原位保留可取证；运维修好或移除坏行后重启会自动重跑升级。
			if h.ID == "" {
				return fmt.Errorf("状态库轻头行 %s 损坏: 行内 ID 为空，布局升级中止", key)
			}
			// key 是行的权威 ID（与 LoadAllMeta 的新校验同口径）：key 本身非法同样中止。
			if verr := validThreadID(key); verr != nil {
				return fmt.Errorf("状态库轻头行 key 非法 %q，布局升级中止: %w", key, verr)
			}
			// 行内 ID 非空但与 key 不符：以 key 为准修正（big 行/目录名/引擎侧全按 key），
			// 否则升级后每次启动 LoadAllMeta 都会因 key≠ID 报错。
			if h.ID != key {
				slog.Warn("状态库轻头行 ID 与 key 不符，布局升级以 key 为准", "key", key, "id", h.ID)
				h.ID = key
			}
			if n, ok := ThreadNum(key); ok && n > highWater {
				highWater = n
			}
			rows = append(rows, upgradeRow{key: append([]byte(nil), k...), head: h})
			return nil
		}); ferr != nil {
			return ferr
		}
		bCorrupt, cerr := tx.CreateBucketIfNotExists(bucketBigCorrupt)
		if cerr != nil {
			return fmt.Errorf("建大字段损坏备份桶失败: %w", cerr)
		}
		for _, r := range rows {
			hasQueue := len(r.head.WakeQueue) > 0 || len(r.head.BgJobs) > 0 || len(r.head.PendingSteer) > 0
			// thread_big 行无论轻头队列是否为空都要校验：损坏行绝不能跳过（本事务末尾无条件把
			// schema_version 推到 2，跳过＝该行以损坏形态永久停在「已升级」库上且不再重试）。
			// - 坏行：先备份原字节留痕再重建干净行。Summary/Diff/Draft 本就解不出来（不可读，
			//   写零值不构成额外损失）；有轻头队列则用队列明细重建并让轻头重写抹数组留计数，
			//   否则轻头任一不载 big 的 save 会按计数把数组置 nil 写回，而 big 仍坏、dirtyBig
			//   不标 → 队列明细（此时盘上唯一可读副本）被静默销毁、计数却留 1 → 永久排队中。
			// - 有效行且无轻头队列：原字节不动（幂等），不重编码。
			// - 有效行且有轻头队列：只补队列三字段，绝不覆盖已有的 Summary/Diff/Draft。
			// - 缺行且有轻头队列：新建带明细的 big 行（v1 库常见：旧库没有 thread_big 行）。
			prev := bBig.Get(r.key)
			bigCorrupt := false
			var big ThreadBig
			if prev != nil {
				if uerr := json.Unmarshal(prev, &big); uerr != nil {
					backupKey := append([]byte(nil), r.key...)
					if bCorrupt.Get(backupKey) == nil {
						if perr := bCorrupt.Put(backupKey, append([]byte(nil), prev...)); perr != nil {
							return perr
						}
					}
					slog.Warn("状态库大字段行损坏，已备份原字节并按轻头队列明细重建",
						"thread", string(r.key), "err", errText(uerr),
						"backup", string(bucketBigCorrupt)+"/"+string(backupKey))
					big = ThreadBig{}
					bigCorrupt = true
				}
			}
			needWriteBig := hasQueue || bigCorrupt
			if needWriteBig {
				if hasQueue {
					big.WakeQueue, big.BgJobs, big.PendingSteer = r.head.WakeQueue, r.head.BgJobs, r.head.PendingSteer
				}
				bigRaw, merr := json.Marshal(big)
				if merr != nil {
					return fmt.Errorf("Thread %s 大字段编码失败: %w", r.key, merr)
				}
				if err := bBig.Put(r.key, bigRaw); err != nil {
					return err
				}
			}
			headRaw, merr := json.Marshal(lightHeader(r.head))
			if merr != nil {
				return fmt.Errorf("Thread %s 轻头编码失败: %w", r.key, merr)
			}
			if err := bThreads.Put(r.key, headRaw); err != nil {
				return err
			}
		}
		// 高水位与行改写同事务写入（不会只升一半）；bumpIDHighWater 是 max(现值, n) 单调，
		// 库里已有更高水位（如新版本已写过）时不会被这次升级降回去。
		if err := bumpIDHighWater(meta, highWater); err != nil {
			return fmt.Errorf("写线程 ID 高水位失败: %w", err)
		}
		return meta.Put([]byte(metaSchemaVersion), []byte(strconv.Itoa(stateSchemaVersion)))
	})
}

// schemaVersion 读 meta 桶的布局版本（缺键=未升级的历史库，按 0 计）。
func (s *StateStore) schemaVersion() (int, error) {
	var v int
	err := s.db.View(func(tx *bbolt.Tx) error {
		var verr error
		v, verr = schemaVersionOf(tx)
		return verr
	})
	return v, err
}

// schemaVersionOf 在给定事务内解析布局版本；值不可解析按损坏返错，绝不猜版本。
func schemaVersionOf(tx *bbolt.Tx) (int, error) {
	b := tx.Bucket(bucketMeta)
	if b == nil {
		return 0, nil
	}
	raw := b.Get([]byte(metaSchemaVersion))
	if raw == nil {
		return 0, nil
	}
	v, err := strconv.Atoi(string(raw))
	if err != nil {
		return 0, fmt.Errorf("状态库布局版本损坏 %q: %w", raw, err)
	}
	if v < 1 {
		return 0, fmt.Errorf("状态库布局版本非法 %q（须为正整数）", raw)
	}
	return v, nil
}

// rejectNewerSchemaVersion 拦住比当前代码更新的库：旧代码只判 ==，会把新库当旧库重写
// （lightHeader 结构体往返丢未知键）并把版本号写回旧值，等于降级覆盖新版库。
func rejectNewerSchemaVersion(dbVer int) error {
	if dbVer <= stateSchemaVersion {
		return nil
	}
	return fmt.Errorf("状态库布局版本 %d 高于当前代码支持的版本 %d，拒绝打开以防降级覆盖；请升级程序后再打开",
		dbVer, stateSchemaVersion)
}
