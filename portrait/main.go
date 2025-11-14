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

// 🔁 이전 상태 저장 (map[string]struct{}로 단순 존재 체크)
var previousStatus = make(map[string]struct{})

// 🔗 Slack Webhook URL
const slackWebhookURL = "https://hooks.slack.com/services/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"

// 📨 Slack 메시지 전송
func sendSlackAlert(text string) {
	payload := map[string]string{"text": text}
	jsonPayload, _ := json.Marshal(payload)

	resp, err := http.Post(slackWebhookURL, "application/json", bytes.NewBuffer(jsonPayload))
	if err != nil {
		log.Println("❌ Slack 전송 실패:", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		log.Println("⚠️ Slack 응답 코드:", resp.Status)
	}
}

// 예약 시간 확인
func checkReservation(firstRun bool) {
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()

	ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	url := "https://whattime.co.kr/portraiteller/lesportrait?time_zone=Asia%2FSeoul&times=2025-09-11T00%3A00%3A00%2B09%3A00"

	var times []string
	err := chromedp.Run(ctx,
		chromedp.Navigate(url),
		chromedp.Sleep(3*time.Second),
		chromedp.Evaluate(`
            Array.from(document.querySelectorAll(".css-a3jd9f")).map(el => el.innerText)
        `, &times),
	)
	if err != nil {
		log.Println("❌ chromedp 실행 실패:", err)
		return
	}

	fmt.Println("===== 포트레이트 현재 예약 가능 시간 =====")

	// 이번 실행에서 확인된 상태
	currentStatus := make(map[string]struct{})

	for _, t := range times {
		fmt.Println("⏰", t)

		_, existed := previousStatus[t]

		// 첫 실행이거나 새로 생긴 시간인 경우
		if firstRun || !existed {
			msg := fmt.Sprintf("🔔 포트레이트 예약 가능 시간 발견: *%s*\n👉 %s", t, url)
			sendSlackAlert(msg)
		}

		// 현재 상태에 기록
		currentStatus[t] = struct{}{}
	}

	// 🔄 이전 상태 갱신
	previousStatus = currentStatus

	fmt.Println("✅ 확인 완료 --------------------------")
}

func main() {
	log.Println("🟢 포트레이트 예약 모니터링 시작...")

	firstRun := true
	for {
		checkReservation(firstRun)
		firstRun = false
		time.Sleep(10 * time.Second)
	}
}
