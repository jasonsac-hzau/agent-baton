package policy

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"baton/internal/agent/tool"
)

// ErrApprovalNotFound 表示审批不存在、已处理或 session 不匹配。
var ErrApprovalNotFound = errors.New("approval not found")

type pendingApproval struct {
	req       tool.ApprovalRequest
	sessionID string
	ch        chan string
}

// Broker 管理待处理审批：阻塞等待 UI 决策，超时/取消/断连一律 fail-closed。
type Broker struct {
	mu      sync.Mutex
	pending map[string]*pendingApproval
	timeout time.Duration
}

// NewBroker 构造审批 broker；timeout <= 0 时默认 10 分钟。
func NewBroker(timeout time.Duration) *Broker {
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	return &Broker{pending: map[string]*pendingApproval{}, timeout: timeout}
}

// Timeout 返回等待超时。
func (b *Broker) Timeout() time.Duration { return b.timeout }

// Request 注册一次审批并阻塞等待决策；context 取消返回 cancelled，超时返回 unavailable。
func (b *Broker) Request(ctx context.Context, req tool.ApprovalRequest) (string, error) {
	if req.ApprovalID == "" {
		return tool.DecisionUnavailable, errors.New("approval id is empty")
	}
	entry := &pendingApproval{req: req, sessionID: req.SessionID, ch: make(chan string, 1)}
	b.mu.Lock()
	if _, exists := b.pending[req.ApprovalID]; exists {
		b.mu.Unlock()
		return tool.DecisionUnavailable, fmt.Errorf("duplicate approval id: %s", req.ApprovalID)
	}
	b.pending[req.ApprovalID] = entry
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if current := b.pending[req.ApprovalID]; current == entry {
			delete(b.pending, req.ApprovalID)
		}
		b.mu.Unlock()
	}()

	timer := time.NewTimer(b.timeout)
	defer timer.Stop()
	select {
	case decision := <-entry.ch:
		return decision, nil
	case <-ctx.Done():
		return tool.DecisionCancelled, nil
	case <-timer.C:
		return tool.DecisionUnavailable, nil
	}
}

// Resolve 提交审批决策：decision 必须是 allowed-once / rejected / always。
func (b *Broker) Resolve(sessionID, approvalID, decision string) (string, error) {
	sessionID = trimSpace(sessionID)
	approvalID = trimSpace(approvalID)
	switch decision {
	case tool.DecisionAllowedOnce, tool.DecisionRejected, "always":
	default:
		return "", fmt.Errorf("不支持的审批决策: %s", decision)
	}
	b.mu.Lock()
	entry := b.pending[approvalID]
	if entry == nil || entry.sessionID != sessionID {
		b.mu.Unlock()
		return "", ErrApprovalNotFound
	}
	delete(b.pending, approvalID)
	b.mu.Unlock()
	entry.ch <- decision
	return decision, nil
}

// Pending 列出会话当前待处理的审批（按 approvalId 排序）。
func (b *Broker) Pending(sessionID string) []tool.ApprovalRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]tool.ApprovalRequest, 0, len(b.pending))
	for _, entry := range b.pending {
		if sessionID == "" || entry.sessionID == sessionID {
			out = append(out, entry.req)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ApprovalID < out[j].ApprovalID })
	return out
}

func trimSpace(value string) string {
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\t' || value[start] == '\n' || value[start] == '\r') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\t' || value[end-1] == '\n' || value[end-1] == '\r') {
		end--
	}
	return value[start:end]
}
