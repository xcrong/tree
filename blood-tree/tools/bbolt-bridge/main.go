// bbolt-bridge：Go 版 Tree 数据（tree.db bbolt + <th_ID>/thread.jsonl）与
// Blood 版 tree-export-1 JSON 互通工具。
//
//	export: bbolt-bridge export <storeDir> > tree-export.json   （Go -> Blood 导入）
//	import: bbolt-bridge import <storeDir> < tree-export.json   （Blood 导出 -> Go）
//
// Blood 无法直读 bbolt 文件格式，故互通经此工具 + 中间 JSON；字段映射取核心子集
// （Branch/Thread/Message/Comment/Memory/Calendar），Go 专有大字段（Diff/WakeQueue 等）不迁移。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"go.etcd.io/bbolt"
)

type Branch struct {
	ID       uint64 `json:"id"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Archived bool   `json:"archived"`
}

type Thread struct {
	ID        uint64 `json:"id"`
	BranchID  uint64 `json:"branch_id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	ParentID  uint64 `json:"parent_id"`
	Archived  bool   `json:"archived"`
	Status    string `json:"status"`
	Model     string `json:"model"`
	Profile   string `json:"profile"`
	Effort    string `json:"effort"`
}

type Message struct {
	ID          uint64 `json:"id"`
	ThreadID    uint64 `json:"thread_id"`
	Role        string `json:"role"`
	Text        string `json:"text"`
	ToolCallID  string `json:"tool_call_id"`
	ToolCalls   string `json:"tool_calls"`
	TS          uint64 `json:"ts"`
	Attachments string `json:"attachments"`
}

type Comment struct {
	ID       uint64 `json:"id"`
	ThreadID uint64 `json:"thread_id"`
	Excerpt  string `json:"excerpt"`
	Body     string `json:"body"`
	Status   string `json:"status"`
	MsgID    uint64 `json:"msg_id"`
	Start    uint64 `json:"start"`
	End      uint64 `json:"end"`
}

type Memory struct {
	ID   uint64 `json:"id"`
	Text string `json:"text"`
}

type CalEvent struct {
	ID     uint64 `json:"id"`
	Title  string `json:"title"`
	When   string `json:"when"`
	Repeat string `json:"repeat"`
	Fired  bool   `json:"fired"`
}

type ExportDoc struct {
	Format   string     `json:"format"`
	Branches []Branch   `json:"branches"`
	Threads  []Thread   `json:"threads"`
	Messages []Message  `json:"messages"`
	Comments []Comment  `json:"comments"`
	Memories []Memory   `json:"memories"`
	Calendar []CalEvent `json:"calendar"`
}

func numID(s string) uint64 {
	for _, prefix := range []string{"th_", "br_", "sub_"} {
		s = strings.TrimPrefix(s, prefix)
	}
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func boolean(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

func exportStore(dir string) error {
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, &bbolt.Options{ReadOnly: true})
	if err != nil {
		return err
	}
	defer db.Close()
	doc := ExportDoc{Format: "tree-export-1"}
	var nextMsg uint64 = 1
	err = db.View(func(tx *bbolt.Tx) error {
		if b := tx.Bucket([]byte("branches")); b != nil {
			_ = b.ForEach(func(k, v []byte) error {
				var m map[string]any
				if json.Unmarshal(v, &m) != nil {
					return nil
				}
				path := ""
				wsRaw, _ := m["workspaces"].([]any)
				if len(wsRaw) == 0 {
					wsRaw, _ = m["Workspaces"].([]any)
				}
				if ws := wsRaw; len(ws) > 0 {
					if w0, ok := ws[0].(map[string]any); ok {
						path = str(w0, "Path", "Dir", "Root")
					}
				}
				doc.Branches = append(doc.Branches, Branch{
					ID: numID(str(m, "id", "ID")), Name: str(m, "title", "Title", "Name"),
					Path: path, Archived: boolean(m, "archived") || boolean(m, "Archived"),
				})
				return nil
			})
		}
		if b := tx.Bucket([]byte("threads")); b != nil {
			_ = b.ForEach(func(k, v []byte) error {
				var m map[string]any
				if json.Unmarshal(v, &m) != nil {
					return nil
				}
				kind := str(m, "Kind")
				parent := numID(str(m, "ParentThreadID", "ParentID"))
				bloodKind := "thread"
				if parent != 0 {
					bloodKind = "sub"
				}
				if kind == "super" || str(m, "ID") == "th_super" {
					bloodKind = "super"
				}
				status := str(m, "Status")
				if status == "running" {
					status = "interrupted"
				}
				doc.Threads = append(doc.Threads, Thread{
					ID: numID(str(m, "ID")), BranchID: numID(str(m, "BranchID")),
					Title: str(m, "Title"), Kind: bloodKind, ParentID: parent,
					Archived: boolean(m, "Archived") || status == "archived",
					Status:   status, Model: str(m, "ModelID", "Model"),
					Profile: str(m, "ProviderID"), Effort: str(m, "ThinkingEffort"),
				})
				return nil
			})
		}
		if b := tx.Bucket([]byte("comments")); b != nil {
			_ = b.ForEach(func(k, v []byte) error {
				var list []map[string]any
				if json.Unmarshal(v, &list) != nil {
					return nil
				}
				for _, m := range list {
					doc.Comments = append(doc.Comments, Comment{
						ID: numID(str(m, "ID")), ThreadID: numID(string(k)),
						Excerpt: str(m, "Excerpt", "Quote", "Text"), Body: str(m, "Body", "Comment"),
						Status: func() string { if v := str(m, "Status"); v != "" { return v }; return "open" }(),
					})
				}
				return nil
			})
		}
		if b := tx.Bucket([]byte("super_memory")); b != nil {
			_ = b.ForEach(func(k, v []byte) error {
				var m map[string]any
				if json.Unmarshal(v, &m) == nil {
					doc.Memories = append(doc.Memories, Memory{ID: numID(str(m, "ID")), Text: str(m, "Text", "Content")})
				} else {
					doc.Memories = append(doc.Memories, Memory{ID: numID(string(k)), Text: string(v)})
				}
				return nil
			})
		}
		if b := tx.Bucket([]byte("super_calendar")); b != nil {
			_ = b.ForEach(func(k, v []byte) error {
				var m map[string]any
				if json.Unmarshal(v, &m) == nil {
					doc.Calendar = append(doc.Calendar, CalEvent{
						ID: numID(str(m, "ID")), Title: str(m, "Text", "Title"),
						When: str(m, "At", "When"), Repeat: str(m, "Repeat"), Fired: boolean(m, "Fired"),
					})
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 消息流：<dir>/th_<id>/thread.jsonl，每行 Message{Role,Blocks[]}
	sort.Slice(doc.Threads, func(i, j int) bool { return doc.Threads[i].ID < doc.Threads[j].ID })
	for _, th := range doc.Threads {
		path := filepath.Join(dir, fmt.Sprintf("th_%d", th.ID), "thread.jsonl")
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			role := str(m, "Role")
			if role == "" {
				role = "user"
			}
			var texts []string
			var calls []map[string]any
			toolCallID := ""
			if blocks, ok := m["Blocks"].([]any); ok {
				for _, raw := range blocks {
					blk, _ := raw.(map[string]any)
					switch str(blk, "Kind") {
					case "text", "dispatch", "done":
						if t := str(blk, "Text"); t != "" {
							texts = append(texts, t)
						}
					case "compact":
						if t := str(blk, "Text"); t != "" {
							texts = append(texts, t)
						}
						role = "compact"
					case "toolcall":
						calls = append(calls, map[string]any{
							"id":   str(blk, "ToolID"),
							"type": "function",
							"function": map[string]any{
								"name": str(blk, "Name"), "arguments": str(blk, "Args"),
							},
						})
					case "toolresult":
						role = "tool"
						toolCallID = str(blk, "ToolID")
						texts = append(texts, str(blk, "Name")+": "+str(blk, "Text"))
					}
				}
			}
			toolCalls := ""
			if len(calls) > 0 {
				raw, _ := json.Marshal(calls)
				toolCalls = string(raw)
			}
			doc.Messages = append(doc.Messages, Message{
				ID: nextMsg, ThreadID: th.ID, Role: role,
				Text: strings.Join(texts, "\n"), ToolCallID: toolCallID, ToolCalls: toolCalls,
			})
			nextMsg++
		}
		f.Close()
	}
	enc := json.NewEncoder(os.Stdout)
	return enc.Encode(doc)
}

func importStore(dir string) error {
	var doc ExportDoc
	if err := json.NewDecoder(os.Stdin).Decode(&doc); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, nil)
	if err != nil {
		return err
	}
	defer db.Close()
	err = db.Update(func(tx *bbolt.Tx) error {
		for _, name := range []string{"threads", "thread_big", "branches", "comments", "meta", "super_memory", "super_calendar"} {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		meta := tx.Bucket([]byte("meta"))
		_ = meta.Put([]byte("schema_version"), []byte("2"))
		var high uint64
		branches := tx.Bucket([]byte("branches"))
		for _, b := range doc.Branches {
			row := map[string]any{
				"id": fmt.Sprintf("br_%d", b.ID), "title": b.Name, "archived": b.Archived,
				"threadIds": []string{},
			}
			if b.Path != "" {
				row["workspaces"] = []map[string]any{{"Path": b.Path}}
			}
			raw, _ := json.Marshal(row)
			if err := branches.Put([]byte(fmt.Sprintf("br_%d", b.ID)), raw); err != nil {
				return err
			}
		}
		threads := tx.Bucket([]byte("threads"))
		for _, t := range doc.Threads {
			if t.ID > high {
				high = t.ID
			}
			status := t.Status
			if status == "" || status == "idle" {
				status = "done"
			}
			if t.Archived {
				status = "archived"
			}
			row := map[string]any{
				"ID": fmt.Sprintf("th_%d", t.ID), "BranchID": fmt.Sprintf("br_%d", t.BranchID),
				"Title": t.Title, "Status": status, "Archived": t.Archived,
				"ProviderID": t.Profile, "ModelID": t.Model, "ThinkingEffort": t.Effort,
				"Children": []string{},
			}
			if t.ParentID != 0 {
				row["ParentThreadID"] = fmt.Sprintf("th_%d", t.ParentID)
				row["Kind"] = "worker"
			}
			raw, _ := json.Marshal(row)
			if err := threads.Put([]byte(fmt.Sprintf("th_%d", t.ID)), raw); err != nil {
				return err
			}
		}
		_ = meta.Put([]byte("id_high_water"), []byte(strconv.FormatUint(high, 10)))
		comments := tx.Bucket([]byte("comments"))
		byThread := map[uint64][]map[string]any{}
		for _, c := range doc.Comments {
			byThread[c.ThreadID] = append(byThread[c.ThreadID], map[string]any{
				"ID": fmt.Sprintf("%d", c.ID), "Excerpt": c.Excerpt, "Body": c.Body,
			})
		}
		for tid, list := range byThread {
			raw, _ := json.Marshal(list)
			if err := comments.Put([]byte(fmt.Sprintf("th_%d", tid)), raw); err != nil {
				return err
			}
		}
		mem := tx.Bucket([]byte("super_memory"))
		for _, m := range doc.Memories {
			raw, _ := json.Marshal(map[string]any{"ID": fmt.Sprintf("%d", m.ID), "Text": m.Text})
			if err := mem.Put([]byte(fmt.Sprintf("%d", m.ID)), raw); err != nil {
				return err
			}
		}
		cal := tx.Bucket([]byte("super_calendar"))
		for _, c := range doc.Calendar {
			raw, _ := json.Marshal(map[string]any{
				"ID": fmt.Sprintf("%d", c.ID), "Text": c.Title, "At": c.When,
				"Repeat": c.Repeat, "Fired": c.Fired,
			})
			if err := cal.Put([]byte(fmt.Sprintf("%d", c.ID)), raw); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 消息流写回 thread.jsonl
	byThread := map[uint64][]Message{}
	for _, m := range doc.Messages {
		byThread[m.ThreadID] = append(byThread[m.ThreadID], m)
	}
	for tid, msgs := range byThread {
		threadDir := filepath.Join(dir, fmt.Sprintf("th_%d", tid))
		if err := os.MkdirAll(threadDir, 0o700); err != nil {
			return err
		}
		var sb strings.Builder
		for _, m := range msgs {
			role := m.Role
			var blocks []map[string]any
			switch {
			case role == "tool":
				name, text, _ := strings.Cut(m.Text, ": ")
				blocks = append(blocks, map[string]any{"Kind": "toolresult", "ToolID": m.ToolCallID, "Name": name, "Text": text})
				role = "tool"
			case role == "compact":
				blocks = append(blocks, map[string]any{"Kind": "compact", "Text": m.Text})
				role = "assistant"
			default:
				if m.Text != "" {
					blocks = append(blocks, map[string]any{"Kind": "text", "Text": m.Text})
				}
				if m.ToolCalls != "" {
					var calls []map[string]any
					_ = json.Unmarshal([]byte(m.ToolCalls), &calls)
					for _, c := range calls {
						fn, _ := c["function"].(map[string]any)
						blocks = append(blocks, map[string]any{
							"Kind": "toolcall", "ToolID": str(c, "id"),
							"Name": str(fn, "name"), "Args": str(fn, "arguments"),
						})
					}
				}
				if role == "system" {
					role = "user"
				}
			}
			raw, _ := json.Marshal(map[string]any{"Role": role, "Blocks": blocks})
			sb.Write(raw)
			sb.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(threadDir, "thread.jsonl"), []byte(sb.String()), 0o600); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "imported branches=%d threads=%d messages=%d into %s\n",
		len(doc.Branches), len(doc.Threads), len(doc.Messages), dir)
	return nil
}

func main() {
	if len(os.Args) != 3 || (os.Args[1] != "export" && os.Args[1] != "import") {
		fmt.Fprintln(os.Stderr, "usage: bbolt-bridge export|import <storeDir>")
		os.Exit(2)
	}
	var err error
	if os.Args[1] == "export" {
		err = exportStore(os.Args[2])
	} else {
		err = importStore(os.Args[2])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bbolt-bridge:", err)
		os.Exit(1)
	}
}
