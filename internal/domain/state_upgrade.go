package domain

import (
	"encoding/json"
	"fmt"
	"log/slog"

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
	upToDate, err := s.schemaUpToDate()
	if err != nil || upToDate {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket(bucketMeta)
		if string(meta.Get([]byte(metaSchemaVersion))) == stateSchemaVersion {
			return nil
		}
		bThreads := tx.Bucket(bucketThreads)
		bBig := tx.Bucket(bucketThreadBig)
		// 先把行全读出来再改桶：bbolt 的 ForEach 期间改同一个桶，迭代结果不确定。
		type upgradeRow struct {
			key  []byte
			head threadHeader
		}
		var rows []upgradeRow
		if ferr := bThreads.ForEach(func(k, v []byte) error {
			var h threadHeader
			if uerr := json.Unmarshal(v, &h); uerr != nil || h.ID == "" {
				// 轻头行整行坏掉＝没有任何可读数据可搬（队列明细就在这行里，解不出来即取不到），
				// 且原字节留在原桶原位不删，运维仍可取回，故跳过这一行不丢可读副本。
				slog.Warn("状态库轻头行损坏，布局升级跳过该行", "err", errText(uerr))
				return nil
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
			// 明细数组搬进 thread_big：只补队列三字段，绝不覆盖已有的 Summary/Diff/Draft。
			if len(r.head.WakeQueue) > 0 || len(r.head.BgJobs) > 0 || len(r.head.PendingSteer) > 0 {
				var big ThreadBig
				if prev := bBig.Get(r.key); prev != nil {
					if uerr := json.Unmarshal(prev, &big); uerr != nil {
						// 坏大字段行绝不能跳过：本事务末尾无条件把 schema_version 推到 2，
						// 跳过＝该行永久停在 v1 形态且不再重试；此后该线程任一不载 big 的轻头
						// save 会按计数把轻头数组置 nil 写回，而 big 仍坏、dirtyBig 不标，
						// 于是队列明细（此时盘上唯一可读副本）被静默销毁、计数却留 1 → 永久排队中。
						// Summary/Diff/Draft 本就解不出来（不可读，写零值不构成额外损失），
						// 故先备份坏字节留痕，再让下面用可读的轻头队列重建干净 big 行，
						// 轻头同步重写（抹数组留计数）→ 该行升级后自洽、队列可继续消费。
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
					}
				}
				big.WakeQueue, big.BgJobs, big.PendingSteer = r.head.WakeQueue, r.head.BgJobs, r.head.PendingSteer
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
		return meta.Put([]byte(metaSchemaVersion), []byte(stateSchemaVersion))
	})
}

// schemaUpToDate 读 meta 桶的布局版本判断是否已是当前版本（缺键=未升级的历史库）。
func (s *StateStore) schemaUpToDate() (bool, error) {
	var ok bool
	err := s.db.View(func(tx *bbolt.Tx) error {
		ok = string(tx.Bucket(bucketMeta).Get([]byte(metaSchemaVersion))) == stateSchemaVersion
		return nil
	})
	return ok, err
}
