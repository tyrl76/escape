package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

var previousStatus = make(map[string]map[string]string)

// 제외할 날짜 목록 (형식: "YYYY-MM-DD")
var excludedDates = map[string]bool{
	"2025-07-29": true,
	"2025-07-31": true,
	"2025-08-01": true,
	"2025-08-02": true,
}

const slackWebhookURL = "https://hooks.slack.com/services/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" // 본인 Slack Webhook

func sendSlackAlert(text string) {
	payload := map[string]string{"text": text}
	body, _ := json.Marshal(payload)
	_, err := http.Post(slackWebhookURL, "application/json", strings.NewReader(string(body)))
	if err != nil {
		log.Println("❌ Slack 전송 실패:", err)
	}
}

func extractBetween(s, start, end string) string {
	i := strings.Index(s, start)
	if i == -1 {
		return ""
	}
	i += len(start)
	j := strings.Index(s[i:], end)
	if j == -1 {
		return ""
	}
	return strings.TrimSpace(s[i : i+j])
}

func checkReservation(date string, retry int) {
	if retry > 1 {
		log.Printf("[%s] ⛔ 최대 재시도 횟수 초과. 스킵합니다.\n", date)
		return
	}

	startDateTime := url.QueryEscape(date + "T00:00:00+09:00")
	urlStr := fmt.Sprintf(
		"https://booking.naver.com/booking/12/bizes/843881/items/6627331?date=%s&startDateTime=%s",
		date, startDateTime,
	)

	log.Printf("[%s] 📡 확인 중: %s\n", date, urlStr)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ctx, cancel = chromedp.NewContext(ctx)
	defer cancel()

	var html string
	err := chromedp.Run(ctx,
		chromedp.Navigate(urlStr),
		chromedp.Sleep(2*time.Second),
		chromedp.OuterHTML("html", &html),
	)
	if err != nil {
		log.Printf("[%s] ❌ chromedp 오류: %v\n", date, err)
		if strings.Contains(err.Error(), "context deadline exceeded") {
			log.Printf("[%s] 🔁 재시도 중...\n", date)
			checkReservation(date, retry+1)
		}
		return
	}

	// 예약 영역이 없다면 전체 매진
	if !strings.Contains(html, "time_area") {
		log.Printf("[%s] ⚠️ 전체 매진 (.time_area 없음)\n", date)
		return
	}

	timeList := extractBetween(html, `<ul class="time_list column_three"`, `</ul>`)
	if timeList == "" {
		log.Printf("[%s] ⚠️ 예약 가능한 항목 없음\n", date)
		return
	}

	lines := strings.Split(timeList, "<li")
	if previousStatus[date] == nil {
		previousStatus[date] = make(map[string]string)
	}

	for _, line := range lines {
		timeStr := extractBetween(line, ">", "</button>")
		if timeStr == "" {
			continue
		}

		status := "예약가능"
		if strings.Contains(line, "unselectable") {
			status = "매진"
		}

		prev := previousStatus[date][timeStr]
		log.Printf("[%s] 시간: %s / 이전: %s → 현재: %s\n", date, timeStr, prev, status)

		if prev != "" && prev != status {
			msg := fmt.Sprintf("🔔 %s 예약 변경 [%s]: %s → %s\n👉 %s", date, timeStr, prev, status, urlStr)
			sendSlackAlert(msg)
		}

		previousStatus[date][timeStr] = status
	}
}

func main() {
	log.SetOutput(os.Stdout)
	log.Println("🟢 네이버 예약 모니터링 시작...")

	for {
		for i := 1; i < 7; i++ {
			date := time.Now().AddDate(0, 0, i).Format("2006-01-02")
			if excludedDates[date] {
				log.Printf("[%s] ⛔ 제외된 날짜, 스킵\n", date)
				continue
			}
			checkReservation(date, 0)
		}
	}
}
