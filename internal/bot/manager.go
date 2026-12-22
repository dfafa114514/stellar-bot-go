package bot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	MaxBulk = 300
	DefaultConcurrency = 12
	DefaultDelayMs     = 250
)

// Manager 管理本进程里的所有假人。
type Manager struct {
	mu    sync.Mutex
	bots  map[string]*Bot
	order []string
}

func NewManager() *Manager {
	return &Manager{bots: make(map[string]*Bot)}
}

func (m *Manager) List() []Snapshot {
	m.mu.Lock()
	names := append([]string(nil), m.order...)
	bots := make([]*Bot, 0, len(names))
	for _, name := range names {
		if b, ok := m.bots[name]; ok {
			bots = append(bots, b)
		}
	}
	m.mu.Unlock()
	out := make([]Snapshot, 0, len(bots))
	for _, b := range bots {
		out = append(out, b.Snapshot())
	}
	return out
}

// AddMany 批量创建假人：每个名字一只，按并发/间隔连接。
func (m *Manager) AddMany(ctx context.Context, base Options, names []string, concurrency, delayMs int) ([]string, error) {
	names = normalizeNames(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("没有可用的假人名字")
	}
	if len(names) > MaxBulk {
		names = names[:MaxBulk]
	}
	if concurrency <= 0 {
		concurrency = DefaultConcurrency
	}
	if delayMs < 0 {
		delayMs = DefaultDelayMs
	}
	created := make([]string, 0, len(names))
	m.mu.Lock()
	for _, name := range names {
		opts := base
		opts.Username = name
		if opts.AuthMode == "littleskin" && opts.Username != "" && opts.LSAccount == "" {
			opts.LSAccount = name
		}
		if old, ok := m.bots[name]; ok {
			old.Stop()
		}
		b := New(opts)
		m.bots[name] = b
		m.order = append(m.order, name)
		created = append(created, name)
	}
	m.mu.Unlock()

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, name := range created {
		m.mu.Lock()
		b := m.bots[name]
		m.mu.Unlock()
		if b == nil {
			continue
		}
		if delayMs > 0 && i > 0 {
			select {
			case <-ctx.Done():
				break
			case <-time.After(time.Duration(delayMs) * time.Millisecond):
			}
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(b *Bot) {
			defer wg.Done()
			defer func() { <-sem }()
			b.Start(ctx)
		}(b)
	}
	go func() {
		wg.Wait()
	}()
	return created, nil
}

// BulkNames 按“名字模板 + 编号区间 + 数量”生成压测名字。
// 模板含 {n} 时替换编号；不含时直接拼在末尾。数量 > 0 时截断到数量。
func BulkNames(template string, start, end, count int) []string {
	template = strings.TrimSpace(template)
	if template == "" {
		template = "bot{n}"
	}
	if start == 0 && end == 0 {
		start, end = 1, 10
	}
	if start == 0 {
		start = 1
	}
	if end == 0 {
		end = start
	}
	if end < start {
		end = start
	}
	if count <= 0 {
		count = end - start + 1
	}
	total := end - start + 1
	if count > total {
		count = total
	}
	if count > MaxBulk {
		count = MaxBulk
	}
	names := make([]string, 0, count)
	hasPlaceholder := strings.Contains(template, "{n}")
	for i := 0; i < count; i++ {
		n := start + i
		var name string
		if hasPlaceholder {
			name = strings.ReplaceAll(template, "{n}", strconv.Itoa(n))
		} else {
			name = template + strconv.Itoa(n)
		}
		names = append(names, name)
	}
	return names
}

func (m *Manager) Remove(name string) bool {
	m.mu.Lock()
	b, ok := m.bots[name]
	if ok {
		delete(m.bots, name)
		m.order = removeString(m.order, name)
	}
	m.mu.Unlock()
	if ok {
		b.Stop()
	}
	return ok
}

func (m *Manager) RemoveAll() int {
	m.mu.Lock()
	bots := m.bots
	m.bots = make(map[string]*Bot)
	m.order = nil
	m.mu.Unlock()
	for _, b := range bots {
		b.Stop()
	}
	return len(bots)
}

func (m *Manager) Get(name string) *Bot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bots[name]
}

func (m *Manager) Command(name, text string) error {
	b := m.Get(name)
	if b == nil {
		return fmt.Errorf("假人 %s 不存在", name)
	}
	if strings.HasPrefix(text, "/") {
		return b.SendCommand(strings.TrimPrefix(text, "/"))
	}
	return b.SendChat(text)
}

func (m *Manager) Broadcast(text string) int {
	m.mu.Lock()
	bots := make([]*Bot, 0, len(m.bots))
	for _, b := range m.bots {
		bots = append(bots, b)
	}
	m.mu.Unlock()
	n := 0
	for _, b := range bots {
		var err error
		if strings.HasPrefix(text, "/") {
			err = b.SendCommand(strings.TrimPrefix(text, "/"))
		} else {
			err = b.SendChat(text)
		}
		if err == nil {
			n++
		}
	}
	return n
}

func normalizeNames(names []string) []string {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || len([]rune(name)) > 16 {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
	}
	return out
}

func removeString(list []string, target string) []string {
	out := list[:0]
	for _, s := range list {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}
