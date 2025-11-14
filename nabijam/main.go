package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly"
)

// 이전 상태 저장
var previousStatus = make(map[string]string)

// Slack Webhook URL
const slackWebhookURL = "https://hooks.slack.com/services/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" // ← 본인 슬랙 Webhook

// Slack 알림 함수
func sendSlackAlert(text string) {
	payload := map[string]string{"text": text}
	body, _ := json.Marshal(payload)

	resp, err := http.Post(slackWebhookURL, "application/json", bytes.NewBuffer(body))
	if err != nil {
		log.Println("❌ Slack 전송 실패:", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Println("⚠️ Slack 응답 상태 코드:", resp.Status)
	}
}

// 예약 상태 확인 함수
func checkReservation() {
	url := "https://nabijam.com/layout/res/home.php?rev_days=2025-08-09&s_theme_num=9&zizum=B&go=rev.make"

	c := colly.NewCollector(
		colly.UserAgent("Mozilla/5.0"),
	)

	c.OnHTML(".theme_box", func(e *colly.HTMLElement) {
		title := strings.TrimSpace(e.DOM.Find(".h3_theme").Text())
		fmt.Println("🎯 테마:", title)

		e.DOM.Find(".time_Area ul.reserve_Time li").Each(func(i int, s *goquery.Selection) {
			timeText := strings.TrimSpace(s.Find(".time").Text())
			status := "알 수 없음"

			if s.Find(".possible").Length() > 0 {
				status = "예약가능"
			} else if s.Find(".impossible").Length() > 0 {
				status = "예약마감"
			}

			prev, exists := previousStatus[timeText]
			if !exists {
				prev = "(없음)"
			}

			fmt.Printf("⏰ %s → %s (이전: %s)\n", timeText, status, prev)

			// 상태 변화 감지 시 Slack 전송
			if exists && status != prev && timeText == "14:50" {
				msg := fmt.Sprintf("🔔 %s 예약 상태 변경: *%s → %s*\n👉 %s", timeText, prev, status, url)
				sendSlackAlert(msg)
			}

			// 상태 저장
			previousStatus[timeText] = status
		})
	})

	c.OnRequest(func(r *colly.Request) {
		fmt.Println("📡 요청 URL:", r.URL.String())
	})

	if err := c.Visit(url); err != nil {
		log.Println("❌ 요청 실패:", err)
	}
}

// main 루프
func main() {
	log.Println("🟢 나비잼 예약 모니터링 시작...")

	for {
		checkReservation()
		time.Sleep(1 * time.Second)
	}
}
