package proto

import "encoding/json"

type AgentInfo struct {
	ID        string `json:"id"`
	Hostname  string `json:"hostname"`
	User      string `json:"user"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	LocalIP   string `json:"local_ip"`
	CPUs      int    `json:"cpus"`
	MemTotal  uint64 `json:"mem_total"`
	MemFree   uint64 `json:"mem_free"`
	StartedAt int64  `json:"started_at"`
	Admin     bool   `json:"admin"`
	Version   string `json:"version"`
}

type Task struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Args json.RawMessage `json:"args,omitempty"`
}

type FileBlob struct {
	Name string `json:"name"`
	B64  string `json:"b64"`
}

type TaskResult struct {
	ID         string     `json:"id"`
	AgentID    string     `json:"agent_id"`
	OK         bool       `json:"ok"`
	Output     string     `json:"output"`
	Files      []FileBlob `json:"files,omitempty"`
	FinishedAt int64      `json:"finished_at"`
}

type ExecArgs struct {
	Command string `json:"command"`
	Cwd     string `json:"cwd"`
}

type PathArgs struct {
	Path string `json:"path"`
}

type UploadArgs struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Data string `json:"data"`
}

type ClipboardArgs struct {
	Action string `json:"action"`
	Text   string `json:"text"`
}

type PowerArgs struct {
	Action string `json:"action"`
}

type FSEntry struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
}

type FSListing struct {
	Path    string    `json:"path"`
	Parent  string    `json:"parent"`
	Entries []FSEntry `json:"entries"`
}
