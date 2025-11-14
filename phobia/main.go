package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

/* ===== Slack 설정 ===== */
const slackWebhookURL = "https://hooks.slack.com/services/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"

/* ===== 모니터링 설정 ===== */
var (
	target = XDungeonTarget{
		Name:     "던전스텔라",
		Date:     "2025-10-30", // ✅ 모니터링할 날짜
		Theme:    "響 : 향",      // ✅ 모니터링할 테마명
		ZizumNum: "9",          // ✅ XDungeon 지점 번호
	}

	pollInterval      = 2 * time.Second // 10초마다 확인
	randomOffsetRatio = 0.25
)

/* ===== 상태 캐시 ===== */
var (
	prevMu         sync.Mutex
	previousStatus = make(map[string]string)
)

/* ===== 구조체 ===== */
type XDungeonTarget struct {
	Name     string
	Date     string
	Theme    string
	ZizumNum string
}

/* ===== Slack 메시지 전송 ===== */
func sendSlackAlert(text string) {
	payload := map[string]string{"text": text}
	jsonPayload, _ := json.Marshal(payload)
	resp, err := http.Post(slackWebhookURL, "application/json", bytes.NewBuffer(jsonPayload))
	if err != nil {
		log.Println("❌ Slack 전송 실패:", err)
		return
	}
	defer resp.Body.Close()
}

/* ===== XDungeon URL 생성 ===== */
func makeXDungeonURL(date, zizum string) string {
	return fmt.Sprintf("https://xdungeon.net/layout/res/home.php?rev_days=%s&s_zizum=%s&go=rev.main", date, zizum)
}

/* ===== HTML 파싱 ===== */
func fetchXDungeonSlots(url, targetTheme string) (map[string]string, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, err
	}

	results := make(map[string]string)
	doc.Find("div.thm_box div.box").Each(func(i int, s *goquery.Selection) {
		theme := strings.TrimSpace(s.Find("p.tit").Text())
		if theme != targetTheme {
			return
		}

		s.Find("div.time_box li.sale").Each(func(_ int, t *goquery.Selection) {
			class, _ := t.Attr("class")
			timeText := strings.TrimSpace(t.Find("a").Text())
			if timeText == "" {
				return
			}

			status := "dead"
			if !strings.Contains(class, "dead") {
				status = "available"
			}
			results[timeText] = status
		})
	})
	return results, nil
}

/* ===== 모니터링 ===== */
func monitorXDungeon(target XDungeonTarget, wg *sync.WaitGroup) {
	defer wg.Done()
	url := makeXDungeonURL(target.Date, target.ZizumNum)

	slots, err := fetchXDungeonSlots(url, target.Theme)
	if err != nil {
		log.Printf("❌ [%s - %s] HTML 파싱 실패: %v\n", target.Name, target.Theme, err)
		return
	}

	if len(slots) == 0 {
		log.Printf("⚠️ [%s - %s] 예약 데이터 없음\n", target.Name, target.Theme)
		return
	}

	for timeText, currentStatus := range slots {
		key := fmt.Sprintf("%s|%s|%s", target.Name, target.Theme, timeText)

		prevMu.Lock()
		prevStatus := previousStatus[key]
		previousStatus[key] = currentStatus
		prevMu.Unlock()

		// 항상 로그 남기기
		log.Printf("[%s - %s] ⏰ %s | 현재: %s | 이전: %s\n",
			target.Name, target.Theme, timeText, currentStatus, prevStatus)

		// 새롭게 예약 가능해졌을 때만 Slack 발송
		if prevStatus != "available" && currentStatus == "available" {
			msg := fmt.Sprintf("🟢 [%s - %s]\n📅 %s ⏰ %s 예약 가능!\n👉 <%s>",
				target.Name, target.Theme, target.Date, timeText, url)
			sendSlackAlert(msg)
			log.Println("🚨 Slack 알림 전송됨:", msg)
		}
	}
}

/* ===== 랜덤 Sleep ===== */
func randomSleep(base time.Duration, ratio float64) time.Duration {
	offset := (rand.Float64()*2 - 1) * ratio
	return time.Duration(float64(base) * (1 + offset))
}

/* ===== main ===== */
func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("🎬 XDungeon [%s - %s] 모니터링 시작 (날짜: %s)\n", target.Name, target.Theme, target.Date)

	for {
		var wg sync.WaitGroup
		wg.Add(1)
		go monitorXDungeon(target, &wg)
		wg.Wait()

		sleepDur := randomSleep(pollInterval, randomOffsetRatio)
		log.Printf("🌀 조회 완료. %.1fs 후 재확인...\n", sleepDur.Seconds())
		time.Sleep(sleepDur)
	}
}
