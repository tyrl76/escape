package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/chromedp/chromedp"
)

// 🔔 Slack Webhook URL (교체)
const slackWebhookURL = "https://hooks.slack.com/services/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"

type Slot struct {
	Theme     string `json:"theme"`
	Time      string `json:"time"`
	Available bool   `json:"available"`
	Label     string `json:"label"`
	Text      string `json:"text"`
}

type Monitor struct {
	Date            string
	PrevAvailable   map[string]struct{} // key = "<theme>|<time>"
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

// 🕐 예약 시간 확인 (RabbitHole 전용: DOM 구조 기반)
func (m *Monitor) checkReservationRabbitHole() {
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()

	ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	url := fmt.Sprintf("https://www.rabbitholeescape.co.kr/reservation?branch=1&theme=&date=%s#list", m.Date)
	var slots []Slot

	js := `(function(){
	  const sections = Array.from(document.querySelectorAll('section.res-item'));
	  const items = [];
	  function text(el){ return (el && el.textContent || '').trim().replace(/\s+/g,' '); }

	  for (const sec of sections) {
	    const theme = text(sec.querySelector('.res-item-info h2')) || '(테마 미확인)';
	    const rows  = Array.from(sec.querySelectorAll('.res-times li'));

	    for (const li of rows) {
	      const btn   = li.querySelector('button, a');
	      if (!btn) continue;

	      const label = text(btn.querySelector('label'));        // 예: "예약불가"
	      let timeTxt = text(btn.querySelector('span'));          // 예: "11:30"
	      const rawTxt = text(btn);

	      if (!timeTxt) {
	        const m = rawTxt.match(/\b([01]?\d|2[0-3]):[0-5]\d\b/);
	        timeTxt = m ? m[0] : '';
	      }
	      if (!timeTxt) continue;

	      let available = true;
	      const neg = /(예약\s*불가|마감|완매|매진|sold\s*out|예약종료|불가)/i;
	      if (neg.test(label) || neg.test(rawTxt)) available = false;

	      if (btn.hasAttribute('disabled')) available = false;
	      const cls = (btn.className || '').toString();
	      if (/(disabled|sold|soldout|off|close)/i.test(cls)) available = false;

	      items.push({ theme: theme, time: timeTxt, available: available, label: label, text: rawTxt });
	    }
	  }
	  return items;
	})()`

	if err := chromedp.Run(ctx,
		chromedp.Navigate(url),
		chromedp.Sleep(3*time.Second),
		chromedp.Evaluate(js, &slots),
	); err != nil {
		log.Println("❌ chromedp 실행 실패:", err)
		return
	}

	now := time.Now().Format("2006-01-02 15:04:05")
	log.Printf("===== [%s] RabbitHole 예약 현황 (date=%s) =====", now, m.Date)

	currentAvailable := make(map[string]struct{})

	if len(slots) == 0 {
		log.Printf("⚠️ [%s] 시간 슬롯을 찾지 못했습니다. (DOM 변경 가능성) date=%s", now, m.Date)
	}

	for _, s := range slots {
		status := "가능"
		if !s.Available {
			status = "불가"
		}
		log.Printf("⏰ [%s] %s — %s (label=%q) | date=%s", s.Theme, s.Time, status, s.Label, m.Date)

		if s.Available {
			key := s.Theme + "|" + s.Time
			currentAvailable[key] = struct{}{}

			// 첫 실행 → 전체 가능 슬롯 알림 / 이후 → 새로 가능해진 슬롯만 알림
			if m.FirstRun {
				msg := fmt.Sprintf("🔔 [%s] RabbitHole 예약 가능: *%s* @ *%s* (date=%s)\n⏱️ %s\n👉 %s",
					m.Date, s.Theme, s.Time, m.Date, now, url)
				sendSlackAlert(msg)
			} else if _, existed := m.PrevAvailable[key]; !existed {
				msg := fmt.Sprintf("🆕 [%s] 새로 가능해짐: *%s* @ *%s* (date=%s)\n⏱️ %s\n👉 %s",
					m.Date, s.Theme, s.Time, m.Date, now, url)
				sendSlackAlert(msg)
			}
		}
	}

	// 상태 갱신
	m.PrevAvailable = currentAvailable
	log.Printf("✅ [%s] 확인 완료 (date=%s) --------------------------", now, m.Date)
}

func (m *Monitor) run() {
	log.Printf("🟢 RabbitHoleReservationMonitor 시작... date=%s", m.Date)
	ticker := time.NewTicker(time.Duration(m.EvalIntervalSec) * time.Second)
	defer ticker.Stop()

	for {
		m.checkReservationRabbitHole()
		m.FirstRun = false
		<-ticker.C
	}
}

func main() {
	log.SetFlags(log.LstdFlags) // 기본: 날짜/시간 로그 포함

	// 👇 원하는 날짜를 여기에 나열 (병렬 모니터링)
	dates := []string{"2025-09-28", "2025-09-24"}

	for _, d := range dates {
		mon := &Monitor{
			Date:            d,
			PrevAvailable:   make(map[string]struct{}),
			FirstRun:        true, // 각 날짜별 첫 실행엔 전체 가능 슬롯 알림
			EvalIntervalSec: 10,   // 30초마다 확인
		}
		go mon.run()
	}

	select {} // 메인 고루틴 유지
}
