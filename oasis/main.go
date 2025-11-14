package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// 🔔 Slack Webhook URL (교체 가능)
const slackWebhookURL = "https://hooks.slack.com/services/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"

type Slot struct {
	Time      string `json:"time"`
	Available bool   `json:"available"`
	Label     string `json:"label"`
}

type Monitor struct {
	Date            string // 예: "2025-09-28"
	ThemeID         string // 예: "6"  (배드 타임)
	ThemeName       string // 예: "배드 타임 (BÆD TIME)"
	PrevAvailable   map[string]struct{}
	FirstRun        bool
	EvalIntervalSec int
}

func sendSlackAlert(text string) {
	payload := map[string]string{"text": text}
	body, _ := json.Marshal(payload)

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(slackWebhookURL, "application/json", bytes.NewBuffer(body))
	if err != nil {
		log.Println("❌ Slack 전송 실패:", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Println("⚠️ Slack 응답 코드:", resp.Status)
	}
}

// Oasis: /ticket?date=YYYY-MM-DD&id=<themeID>
// 버튼 구조 예:
// <button class="room_btn room_btn6 ... btn-opened" data-tm="6" data-time="10:00">10:00</button>
// <button class="room_btn room_btn6 ... btn-closed" disabled ...>11:40</button>
func (m *Monitor) checkReservationOasis() {
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()

	// 전역 타임아웃
	ctx, cancel = context.WithTimeout(ctx, 40*time.Second)
	defer cancel()

	// 헤드리스 탐지 회피용 UA
	_ = chromedp.Run(ctx, emulation.SetUserAgentOverride(
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "+
			"(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"))

	url := fmt.Sprintf("https://oasismuseum.com/ticket?date=%s&id=%s", m.Date, m.ThemeID)
	var slots []Slot

	// 대상 버튼이 렌더링될 때까지 폴링(최대 ~10초)
	waitButtons := chromedp.ActionFunc(func(ctx context.Context) error {
		deadline := time.Now().Add(10 * time.Second)
		sel := fmt.Sprintf(`document.querySelectorAll('button.room_btn[data-tm="%s"]').length>0`, m.ThemeID)
		for {
			var ok bool
			if err := chromedp.Evaluate(sel, &ok).Do(ctx); err == nil && ok {
				return nil
			}
			if time.Now().After(deadline) {
				return errors.New("buttons not found (timeout)")
			}
			time.Sleep(200 * time.Millisecond)
		}
	})

	// 수집 JS (HTML 구조에 정확히 맞춤)
	js := fmt.Sprintf(`(function(){
	  const btns = Array.from(document.querySelectorAll('button.room_btn[data-tm="%s"]'));
	  const items = [];
	  for (const b of btns) {
	    const label = (b.textContent || '').trim().replace(/\s+/g,' ');
	    const hhmm  = b.getAttribute('data-time') || label;
	    const cls   = (b.className || '').toString();
	    const disabled = !!b.disabled || b.hasAttribute('disabled');
	    const closed = /btn-closed/i.test(cls) || disabled;
	    items.push({ time: hhmm, available: !closed, label: label });
	  }
	  // 중복 제거 + 정렬
	  const map = {};
	  for (const it of items) { map[it.time] = it.available ? true : (map[it.time] || false); }
	  const out = Object.keys(map).sort().map(t => ({ time: t, available: map[t], label: t }));
	  return out;
	})()`, m.ThemeID)

	if err := chromedp.Run(ctx,
		chromedp.Navigate(url),
		chromedp.Sleep(500*time.Millisecond),
		waitButtons,                          // 버튼 등장까지 대기
		chromedp.Sleep(800*time.Millisecond), // AJAX 후 클래스타입 안정화 대기
		chromedp.Evaluate(js, &slots),        // 슬롯 수집
	); err != nil {
		log.Println("❌ chromedp 실행 실패:", err)
		return
	}

	now := time.Now().Format("2006-01-02 15:04:05")
	log.Printf("===== [%s] Oasis 예약 현황 (date=%s, theme=%s) =====", now, m.Date, m.ThemeName)

	current := make(map[string]struct{})
	if len(slots) == 0 {
		log.Printf("⚠️ 시간 버튼을 찾지 못했습니다. (DOM 변경/전부 마감 가능성) | date=%s", m.Date)
	}

	for _, s := range slots {
		state := "가능"
		if !s.Available {
			state = "불가"
		}
		log.Printf("⏰ %s — %s", s.Time, state)

		if s.Available {
			current[s.Time] = struct{}{}
			if m.FirstRun {
				msg := fmt.Sprintf("🔔 [Oasis] %s @ *%s* (date=%s)\n⏱️ %s\n👉 %s", m.ThemeName, s.Time, m.Date, now, url)
				sendSlackAlert(msg)
			} else if _, existed := m.PrevAvailable[s.Time]; !existed {
				msg := fmt.Sprintf("🆕 [Oasis] 새로 가능: %s @ *%s* (date=%s)\n⏱️ %s\n👉 %s", m.ThemeName, s.Time, m.Date, now, url)
				sendSlackAlert(msg)
			}
		}
	}

	m.PrevAvailable = current
	log.Printf("✅ [%s] 확인 완료 -------------------------- (date=%s, theme=%s)", now, m.Date, m.ThemeName)
}

func (m *Monitor) run() {
	log.Printf("🟢 OasisReservationMonitor 시작... date=%s, theme=%s(id=%s)", m.Date, m.ThemeName, m.ThemeID)
	ticker := time.NewTicker(time.Duration(m.EvalIntervalSec) * time.Second)
	defer ticker.Stop()

	for {
		m.checkReservationOasis()
		m.FirstRun = false
		<-ticker.C
	}
}

func main() {
	log.SetFlags(log.LstdFlags) // 로그에 현재 시간 포함

	// 배드 타임(테마 id=6), 날짜 예시
	mon := &Monitor{
		Date:            "2025-09-28",
		ThemeID:         "6",
		ThemeName:       "[오아시스 뮤지엄 홍대] 배드 타임 (BÆD TIME)",
		PrevAvailable:   make(map[string]struct{}),
		FirstRun:        true, // 첫 실행에 전체 가능 알림
		EvalIntervalSec: 20,   // 주기(초)
	}
	mon.run()
}
