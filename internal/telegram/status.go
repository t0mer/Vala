package telegram

import (
	"context"
	"html"
	"strings"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/i18n"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
)

// status lists the chat's active requests; the approver sees everyone's.
func (s *Service) status(ctx context.Context, a asked) {
	all := a.chatID == s.cfg.ApproverChatID && a.userID == s.cfg.ApproverChatID
	var list []store.Request
	var err error
	if all {
		list, err = s.requests.Store().InStates(ctx, request.Active...)
	} else {
		list, err = s.requests.Store().ForChat(ctx, a.chatID, request.Active...)
	}
	if err != nil {
		s.replyFailure(ctx, a, err)
		return
	}
	if len(list) == 0 {
		s.reply(ctx, a.chatID, i18n.T(a.lang, "no_requests"))
		return
	}

	// One look at the queue serves every line. Without it the states are still
	// worth showing.
	s.typing(ctx, a.chatID)
	queue, err := s.requests.Catalog().Arr.Queue(ctx, true)
	if err != nil {
		s.log.Warn("reading the queue", "error", err)
	}

	var blocks []string
	length := 0
	for _, r := range list {
		title := r.Title
		if r.Year > 0 {
			title += " (" + itoa(r.Year) + ")"
		}
		lines := []string{"<b>" + html.EscapeString(i18n.Isolate(cut(title, 150))) + "</b>"}
		if all && !s.requests.Merged(r) {
			lines = append(lines, html.EscapeString(i18n.T(a.lang, "asked_by", "name", i18n.Isolate(cut(r.RequesterName, 60)))))
		}
		lines = append(lines, i18n.T(a.lang, "status_"+r.State))
		if progress, ok := arr.Summarize(queue.Items, r.Where(), r.ItemID); ok && r.ItemID != "" &&
			(r.State == request.Fetching || r.State == request.Stuck) {
			lines = append(lines, html.EscapeString(progressLine(a.lang, progress)))
		}
		block := strings.Join(lines, "\n")
		if length += visible(block) + 2; length > textLimit {
			s.reply(ctx, a.chatID, strings.Join(blocks, "\n\n"))
			blocks, length = nil, visible(block)
		}
		blocks = append(blocks, block)
	}
	s.reply(ctx, a.chatID, strings.Join(blocks, "\n\n"))
}
