package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// TestSuperTreeListAllUnarchived：tree_list 是「全盘」口径——回全部未归档的 Branch/
// Thread/SubThread，不设条数上限也不截断（改造前上限 100 且把归档会话混在列表里）；
// 已归档的 Thread/SubThread 不进列表，但仍可经 tree_search 找到。
func TestSuperTreeListAllUnarchived(t *testing.T) {
	e := newSuperTestEngine(t, &superStubProvider{text: "ok"})
	super := mustEnsureSuper(t, e)
	ctx := context.Background()
	dir := t.TempDir()
	br, err := e.CreateBranch(ctx, "在办分支", []domain.Workspace{{Path: dir}})
	if err != nil {
		t.Fatal(err)
	}
	// 超过旧上限 100：未归档必须一条不落全数返回。
	const liveCount = 120
	liveIDs := make([]string, 0, liveCount)
	for i := 0; i < liveCount; i++ {
		th, err := e.CreateBranchThread(br.ID, fmt.Sprintf("在办 %03d", i),
			[]domain.Workspace{{Path: dir}}, testProviderID, "", "")
		if err != nil {
			t.Fatalf("建第 %d 个 Thread 失败: %v", i, err)
		}
		liveIDs = append(liveIDs, th.ID)
	}
	// 归档的 Thread 与 SubThread 都不该出现在全盘列表里。
	archivedThread, err := e.CreateBranchThread(br.ID, "已归档任务",
		[]domain.Workspace{{Path: dir}}, testProviderID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ArchiveThread(archivedThread.ID, true); err != nil {
		t.Fatalf("归档 Thread 失败: %v", err)
	}
	liveSubID := e.nextThreadID()
	archivedSubID := e.nextThreadID()
	e.mu.Lock()
	e.subThreads[liveSubID] = &domain.SubThread{
		ID: liveSubID, ParentThreadID: liveIDs[0], BranchID: br.ID,
		Kind: domain.KindWorker, Title: "在办子单", Status: domain.StatusSucceeded,
	}
	e.subThreads[archivedSubID] = &domain.SubThread{
		ID: archivedSubID, ParentThreadID: liveIDs[0], BranchID: br.ID,
		Kind: domain.KindWorker, Title: "已归档子单", Status: domain.StatusArchived,
		PreArchiveStatus: domain.StatusSucceeded,
	}
	e.mu.Unlock()

	res := superTool(t, e, super.ID, "tree_list", `{"description":"看全盘"}`)
	if res.IsErr {
		t.Fatalf("tree_list 失败: %s", res.Output)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(res.Output), &raw); err != nil {
		t.Fatalf("tree_list 非 JSON: %v %s", err, res.Output)
	}
	if _, has := raw["truncated"]; has {
		t.Fatalf("tree_list 完整无截断，不该再回 truncated 字段: %s", res.Output)
	}
	var got struct {
		Branches     []map[string]any `json:"branches"`
		Threads      []map[string]any `json:"threads"`
		TotalThreads int              `json:"totalThreads"`
	}
	if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
		t.Fatalf("tree_list 载荷不符: %v %s", err, res.Output)
	}
	seen := make(map[string]struct{}, len(got.Threads))
	for _, it := range got.Threads {
		id, _ := it["id"].(string)
		seen[id] = struct{}{}
	}
	if len(seen) != len(got.Threads) {
		t.Fatalf("tree_list 返回行 id 有重复: %s", res.Output)
	}
	for _, id := range liveIDs {
		if _, ok := seen[id]; !ok {
			t.Fatalf("tree_list 应含全部未归档 Thread，缺 %s（实回 %d 行）", id, len(got.Threads))
		}
	}
	if _, ok := seen[liveSubID]; !ok {
		t.Fatalf("tree_list 应含未归档 SubThread %s", liveSubID)
	}
	if _, ok := seen[archivedThread.ID]; ok {
		t.Fatalf("tree_list 不应含已归档 Thread %s", archivedThread.ID)
	}
	if _, ok := seen[archivedSubID]; ok {
		t.Fatalf("tree_list 不应含已归档 SubThread %s", archivedSubID)
	}
	if got.TotalThreads != len(got.Threads) {
		t.Fatalf("totalThreads 应等于返回行数（完整无截断），实际 total=%d rows=%d",
			got.TotalThreads, len(got.Threads))
	}
	// Branch 行在且 threadCount 与列表同口径（只数未归档顶层 Thread）。
	foundBranch := false
	for _, b := range got.Branches {
		if b["id"] != br.ID {
			continue
		}
		foundBranch = true
		if b["threadCount"] != float64(liveCount) {
			t.Fatalf("Branch threadCount 应只数未归档 Thread=%d，实际 %v", liveCount, b["threadCount"])
		}
	}
	if !foundBranch {
		t.Fatalf("tree_list 应含 Branch %s: %s", br.ID, res.Output)
	}

	// 归档会话仍可经 tree_search 找到（search 扫描面不按归档过滤）。
	for query, wantID := range map[string]string{
		"已归档任务": archivedThread.ID,
		"已归档子单": archivedSubID,
	} {
		sres := superTool(t, e, super.ID, "tree_search", `{"description":"搜归档","query":"`+query+`"}`)
		if sres.IsErr {
			t.Fatalf("tree_search %q 失败: %s", query, sres.Output)
		}
		var sh struct {
			Hits []map[string]any `json:"hits"`
		}
		if err := json.Unmarshal([]byte(sres.Output), &sh); err != nil {
			t.Fatalf("tree_search 非 JSON: %v %s", err, sres.Output)
		}
		hit := false
		for _, h := range sh.Hits {
			if h["threadId"] == wantID {
				hit = true
			}
		}
		if !hit {
			t.Fatalf("tree_search %q 应命中已归档会话 %s，实际 %s", query, wantID, sres.Output)
		}
	}
	// 取消归档后重新出现在 tree_list。
	if err := e.ArchiveThread(archivedThread.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	res = superTool(t, e, super.ID, "tree_list", `{"description":"再看全盘"}`)
	if !containsThreadID(t, res.Output, archivedThread.ID) {
		t.Fatalf("取消归档后 Thread %s 应回到 tree_list: %s", archivedThread.ID, res.Output)
	}
}

// containsThreadID 判 tree_list 回包里是否有该会话行（避免逐字段再解析）。
func containsThreadID(t *testing.T, output, id string) bool {
	t.Helper()
	var got struct {
		Threads []map[string]any `json:"threads"`
	}
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatalf("tree_list 非 JSON: %v %s", err, output)
	}
	for _, it := range got.Threads {
		if it["id"] == id {
			return true
		}
	}
	return false
}
