package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly"
)

/* ===================== 사용자 설정 ===================== */

// ✅ 지점(브랜치) ID
const BRANCH_ID = 2

// ✅ 폴링 주기
const POLL_INTERVAL = 5 * time.Second

// ✅ 동시에 몇 개까지 확인할지(사이트 과부하/차단 방지)
const MAX_CONCURRENCY = 6

// ✅ Slack Webhook (본인 것으로 교체)
const slackWebhookURL = "https://hooks.slack.com/services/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"

// ✅ 모니터링할 테마 입력(이름 또는 theme 숫자 ID 문자열 섞어서 OK)
var TARGET_THEME_INPUTS = []string{
	// "잔향",
	// "스텔라", // 페이지에 없어도 검사됨
	"피노키오",
}

// ✅ 모니터링할 날짜들(YYYY-MM-DD)
var TARGET_DATES = []string{
	"2025-11-14",
	"2025-11-15",
	"2025-11-16",
	"2025-11-17",
	"2025-11-18",
	"2025-11-19",
	"2025-11-20",
}

/* ===================== 내부 상태 / 동시성 ===================== */

// 이전 상태 캐시: key = "테마명(실제타이틀)|날짜|시간" → "문구(예약가능/마감 등)"
var (
	prevMu         sync.Mutex
	previousStatus = make(map[string]string)
)

var sem = make(chan struct{}, MAX_CONCURRENCY)

/* ===================== 공통 유틸 ===================== */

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
		log.Println("⚠️ Slack 응답 상태 코드:", resp.Status)
	}
}

func reservationURL(branch int, themeID string, date string) string {
	base := "https://xn--2e0b040a4xj.com/reservation"
	v := url.Values{}
	v.Set("branch", fmt.Sprintf("%d", branch))
	if themeID != "" {
		v.Set("theme", themeID)
	}
	if date != "" {
		v.Set("date", date)
	}
	return base + "?" + v.Encode()
}

// 숫자여부
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

/* ===================== 제목 정규화/매칭 ===================== */

// 공백/특수문자 제거, 소문자화, 한글은 그대로
func normalizeTitle(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "（", "(")
	s = strings.ReplaceAll(s, "）", ")")
	s = strings.ReplaceAll(s, " ", "")

	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '(' || r == ')' || (r >= '가' && r <= '힣') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// "纹身(문신)" → ["纹身(문신)", "문신"] 후보 추출
func aliasesFromTitle(title string) []string {
	t := normalizeTitle(title)
	out := []string{t}
	if i := strings.IndexRune(t, '('); i >= 0 {
		if j := strings.IndexRune(t[i:], ')'); j > 0 {
			alias := t[i+1 : i+j]
			if alias != "" {
				out = append(out, alias)
			}
		}
	}
	return out
}

// 입력 테마명(혹은 별칭)이 블록 타이틀과 매칭되는지
func themeMatches(input string, blockTitle string) bool {
	ni := normalizeTitle(input)
	for _, al := range aliasesFromTitle(blockTitle) {
		if al == ni || strings.Contains(al, ni) || strings.Contains(ni, al) {
			return true
		}
	}
	return false
}

/* ===================== 테마 ID 추출 ===================== */

func ResolveThemeIDs(branch int, sampleDate string) (map[string]string, error) {
	resolved := map[string]string{}
	u := reservationURL(branch, "", sampleDate)

	c := colly.NewCollector(colly.UserAgent("Mozilla/5.0"))

	c.OnRequest(func(r *colly.Request) {
		log.Println("📡 테마ID 스캔 요청:", r.URL.String())
	})

	reThemeJSON := regexp.MustCompile(`"theme"\s*:\s*(\d+)`)
	reThemeHref := regexp.MustCompile(`[\?&]theme=(\d+)`)

	c.OnHTML("div.eve-mopa", func(e *colly.HTMLElement) {
		title := strings.TrimSpace(e.DOM.Find("h2.ff-bhs.pax3").Text())
		if title == "" {
			return
		}

		var themeID string
		blockText := e.DOM.Text()
		if m := reThemeJSON.FindStringSubmatch(blockText); len(m) == 2 {
			themeID = m[1]
		}

		if themeID == "" {
			e.DOM.Find("a[href*='theme=']").EachWithBreak(func(_ int, s *goquery.Selection) bool {
				if href, ok := s.Attr("href"); ok {
					if m := reThemeHref.FindStringSubmatch(href); len(m) == 2 {
						themeID = m[1]
						return false
					}
				}
				return true
			})
		}

		if themeID != "" {
			if _, exists := resolved[title]; !exists {
				resolved[title] = themeID
			}
		}
	})

	if err := c.Visit(u); err != nil {
		return nil, err
	}
	return resolved, nil
}

/* ===================== 단일 조합 검사 ===================== */

func checkOne(branch int, themeID, themeTitle, date string, wg *sync.WaitGroup) {
	defer wg.Done()
	sem <- struct{}{}
	defer func() { <-sem }()

	u := reservationURL(branch, themeID, date)
	c := colly.NewCollector(colly.UserAgent("Mozilla/5.0"))

	c.OnRequest(func(r *colly.Request) {
		log.Printf("🔎 [%s | %s] 요청: %s\n", themeTitle, date, r.URL.String())
	})

	foundAny := false
	c.OnHTML("div.eve-mopa", func(e *colly.HTMLElement) {
		title := strings.TrimSpace(e.DOM.Find("h2.ff-bhs.pax3").Text())
		if title == "" {
			return
		}
		if !themeMatches(themeTitle, title) && !themeMatches(title, themeTitle) && themeTitle != title {
			return
		}

		foundSlot := false
		e.DOM.Find("ul.res-times.kit li").Each(func(i int, s *goquery.Selection) {
			foundSlot = true
			currStatus := strings.TrimSpace(s.Find("button label").Text())
			currTime := strings.TrimSpace(s.Find("button span.ff-bhs").Text())
			if currTime == "" || currStatus == "" {
				return
			}

			key := themeTitle + "|" + date + "|" + currTime

			prevMu.Lock()
			prev := previousStatus[key]
			changed := prev != "" && prev != currStatus
			if prev == "" {
				previousStatus[key] = currStatus
			} else if changed {
				previousStatus[key] = currStatus
			}
			prevMu.Unlock()

			foundAny = true

			if prev == "" {
				log.Printf("🆕 [%s | %s] %s = %s (초기)\n", themeTitle, date, currTime, currStatus)
				if isAvailable(currStatus) {
					msg := fmt.Sprintf("🟢 *%s* %s %s 최초 상태: *%s*\n👉 <%s>",
						themeTitle, date, currTime, currStatus, u)
					sendSlackAlert(msg)
				}
			} else if changed {
				log.Printf("🔁 [%s | %s] %s: %s → %s\n", themeTitle, date, currTime, prev, currStatus)

				// 🔸 '불가→가능' 인 경우에만 Slack 알림 발송
				prevLower := strings.ToLower(prev)
				currLower := strings.ToLower(currStatus)

				isPrevUnavailable := strings.Contains(prevLower, "불가") || strings.Contains(prevLower, "마감") || strings.Contains(prevLower, "closed")
				isCurrAvailable := strings.Contains(currLower, "가능") || strings.Contains(currLower, "open")

				if isPrevUnavailable && isCurrAvailable {
					msg := fmt.Sprintf("🟢 *%s* %s %s 예약 상태 변경: *%s → %s*\n👉 <%s>",
						themeTitle, date, currTime, prev, currStatus, u)
					sendSlackAlert(msg)
				}
			} else {
				log.Printf("✅ [%s | %s] %s = %s (변화 없음)\n", themeTitle, date, currTime, currStatus)
			}
		})

		if !foundSlot {
			log.Printf("🚫 [%s | %s] 예약 가능한 시간 없음 (모두 마감 또는 페이지 구조 변경 가능)\n", themeTitle, date)
		}
	})

	c.OnScraped(func(r *colly.Response) {
		if !foundAny {
			log.Printf("🚫 [%s | %s] 페이지에 테마 블록이 없습니다 (ID 미확인 또는 비노출)\n", themeTitle, date)
		}
	})

	if err := c.Visit(u); err != nil {
		log.Printf("❌ Visit 오류 [%s | %s]: %v\n", themeTitle, date, err)
	}
}

/* ===================== 메인 루프 ===================== */

func main() {
	if len(TARGET_DATES) == 0 {
		log.Fatal("TARGET_DATES 가 비어있습니다.")
	}
	sampleDate := TARGET_DATES[0]

	nameToID, err := ResolveThemeIDs(BRANCH_ID, sampleDate)
	if err != nil {
		log.Fatalf("테마 ID 확인 실패: %v", err)
	}

	type themePair struct {
		Title string
		ID    string
	}
	var themes []themePair

	for _, input := range TARGET_THEME_INPUTS {
		in := strings.TrimSpace(input)
		if in == "" {
			continue
		}

		if isDigits(in) {
			id := in
			title := ""
			for realTitle, gotID := range nameToID {
				if gotID == id {
					title = realTitle
					break
				}
			}
			if title == "" {
				title = "theme-" + id
			}
			themes = append(themes, themePair{Title: title, ID: id})
			continue
		}

		matched := false
		for realTitle, id := range nameToID {
			if themeMatches(in, realTitle) {
				themes = append(themes, themePair{Title: realTitle, ID: id})
				matched = true
				break
			}
		}

		if !matched {
			log.Printf("⚠️ '%s' 테마의 ID를 찾지 못했습니다. 페이지 미노출 또는 모든 슬롯 마감 상태일 수 있습니다.\n", in)
			themes = append(themes, themePair{Title: in, ID: ""})
		}
	}

	if len(themes) == 0 {
		log.Fatal("확인 가능한 테마가 없습니다.")
	}

	log.Println("✅ 테마 매핑 결과:")
	for _, t := range themes {
		idText := t.ID
		if idText == "" {
			idText = "(ID 미확인)"
		}
		log.Printf(" - %s -> theme=%s\n", t.Title, idText)
	}

	for {
		var wg sync.WaitGroup
		for _, t := range themes {
			for _, d := range TARGET_DATES {
				wg.Add(1)
				go checkOne(BRANCH_ID, t.ID, t.Title, d, &wg)
			}
		}
		wg.Wait()
		time.Sleep(POLL_INTERVAL)
	}
}

/* ===================== 상태 판별 ===================== */

func isAvailable(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	if strings.Contains(s, "예약") && strings.Contains(s, "가능") {
		return true
	}
	if strings.Contains(s, "가능") {
		return true
	}
	if strings.Contains(s, "available") || strings.Contains(s, "open") {
		return true
	}
	return false
}
