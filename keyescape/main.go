package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

/* ===== Slack 설정 ===== */
const slackWebhookURL = "https://hooks.slack.com/services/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"

/* ===== 모니터링 설정 ===== */
var (
	targetDates = []string{
		"2025-11-10",
	}

	themes = []ThemeConfig{
		// {
		// 	NameHint:  "AYAKO (후즈데어)",
		// 	ZizumNum:  "23",
		// 	ThemeNum:  "71",
		// 	ThemeInfo: "63",
		// 	BaseURL:   "https://keyescape.com",
		// 	CustomDates: []string{
		// 		"2025-10-26",
		// 	},
		// },
		// {
		// 	NameHint:  "필바에 (메모리컴퍼니)",
		// 	ZizumNum:  "18",
		// 	ThemeNum:  "57",
		// 	ThemeInfo: "34",
		// 	BaseURL:   "https://keyescape.com",
		// },
		// {
		// 	NameHint:  "필바스 (메모리컴퍼니)",
		// 	ZizumNum:  "18",
		// 	ThemeNum:  "58",
		// 	ThemeInfo: "35",
		// 	BaseURL:   "https://keyescape.com",
		// },
		// {
		// 	NameHint:  "필바밥 (메모리컴퍼니)",
		// 	ZizumNum:  "18",
		// 	ThemeNum:  "59",
		// 	ThemeInfo: "36",
		// 	BaseURL:   "https://keyescape.com",
		// },
		// {
		// 	NameHint:  "포프리",
		// 	ZizumNum:  "19",
		// 	ThemeNum:  "63",
		// 	ThemeInfo: "41",
		// 	BaseURL:   "https://keyescape.com",
		// },
		// {
		// 	NameHint:  "투투 (후즈데어)",
		// 	ZizumNum:  "23",
		// 	ThemeNum:  "69",
		// 	ThemeInfo: "60",
		// 	BaseURL:   "https://keyescape.com",
		// 	CustomDates: []string{
		// 		"2025-11-08",
		// 	},
		// },
		{
			NameHint:  "머머패",
			ZizumNum:  "19",
			ThemeNum:  "60",
			ThemeInfo: "38",
			BaseURL:   "https://keyescape.com",
			CustomDates: []string{
				"2025-11-10",
			},
		},
	}
	pollInterval      = 2 * time.Second
	requestTimeout    = 12 * time.Second
	monitorStartHour  = 0
	monitorEndHour    = 24
	randomOffsetRatio = 0.2
)

/* ===== 상태 캐시 ===== */
var (
	prevMu         sync.Mutex
	previousStatus = make(map[string]string)
)

/* ===== 공통 구조체 ===== */
type ThemeConfig struct {
	NameHint    string
	ZizumNum    string
	ThemeNum    string
	ThemeInfo   string
	BaseURL     string
	CustomDates []string // ✅ 개별 날짜 지정 (없으면 targetDates 사용)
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

/* ===== HTTP 공통 ===== */
func postForm(base, path string, vals url.Values) (*http.Response, error) {
	client := &http.Client{Timeout: requestTimeout}
	req, err := http.NewRequest("POST", base+path, bytes.NewBufferString(vals.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Go-http-client)")
	return client.Do(req)
}

/* ===== API 구조체 ===== */
type GetThemeDateResp struct {
	Status bool       `json:"status"`
	Data   *ThemeInfo `json:"data"`
	Msg    string     `json:"msg"`
}

type ThemeInfo struct {
	Name string `json:"name"`
}

type TimeSlotsResp struct {
	Status bool       `json:"status"`
	Data   []TimeSlot `json:"data"`
	Msg    string     `json:"msg"`
}

type TimeSlot struct {
	HH      string          `json:"hh"`
	MM      string          `json:"mm"`
	Enable  string          `json:"enable"`
	NumRaw  json.RawMessage `json:"num"`
	SaleTxt *string         `json:"sale_txt"`
}

func (t TimeSlot) Num() string {
	s := strings.TrimSpace(string(t.NumRaw))
	s = strings.Trim(s, "\"")
	return s
}

/* ===== 테마 이름 조회 ===== */
func fetchThemeName(conf ThemeConfig) string {
	form := url.Values{}
	form.Set("t", "get_theme_date")
	form.Set("num", conf.ThemeInfo)

	resp, err := postForm(conf.BaseURL, "/controller/run_proc.php", form)
	if err != nil {
		log.Printf("⚠️ [%s] 테마 이름 조회 실패: %v", conf.NameHint, err)
		return conf.NameHint
	}
	defer resp.Body.Close()

	var out GetThemeDateResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || !out.Status {
		log.Printf("⚠️ [%s] 테마 이름 파싱 실패: %v", conf.NameHint, err)
		return conf.NameHint
	}
	if out.Data != nil && out.Data.Name != "" {
		return out.Data.Name
	}
	return conf.NameHint
}

/* ===== 시간표 조회 ===== */
func fetchTimeSlots(conf ThemeConfig, date string) (*TimeSlotsResp, error) {
	form := url.Values{}
	form.Set("t", "get_theme_time")
	form.Set("date", date)
	form.Set("zizumNum", conf.ZizumNum)
	form.Set("themeNum", conf.ThemeNum)
	form.Set("endDay", "0")

	resp, err := postForm(conf.BaseURL, "/controller/run_proc.php", form)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var out TimeSlotsResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if !out.Status {
		return &out, fmt.Errorf("server status=false msg=%s", out.Msg)
	}
	return &out, nil
}

/* ===== 단일 테마 × 날짜 모니터링 ===== */
func monitorThemeDate(conf ThemeConfig, themeName, date string, wg *sync.WaitGroup) {
	defer wg.Done()

	ts, err := fetchTimeSlots(conf, date)
	if err != nil {
		log.Printf("❌ [%s | %s] 시간표 조회 실패: %v\n", themeName, date, err)
		return
	}

	if len(ts.Data) == 0 {
		log.Printf("⚠️ [%s | %s] 시간표 데이터 없음.\n", themeName, date)
		return
	}

	for _, s := range ts.Data {
		hour, _ := strconv.Atoi(s.HH)
		key := fmt.Sprintf("%s|%s|%s:%s", themeName, date, s.HH, s.MM)
		status := strings.ToLower(strings.TrimSpace(s.Enable))

		inTargetRange := hour >= monitorStartHour && hour < monitorEndHour

		prevMu.Lock()
		prev := previousStatus[key]
		changed := prev != "" && prev != status
		if prev == "" {
			previousStatus[key] = status
		} else if changed {
			previousStatus[key] = status
		}
		prevMu.Unlock()

		log.Printf("[%s | %s] 🕐 %s:%s 상태: %s (이전: %s)\n", themeName, date, s.HH, s.MM, status, prev)

		if inTargetRange && status == "y" && (prev == "" || changed) {
			msg := fmt.Sprintf(
				"🟢 *%s* %s %s:%s 예약 가능!\n👉 <%s/reservation1.php?zizum_num=%s&theme_num=%s>",
				themeName, date, s.HH, s.MM, conf.BaseURL, conf.ZizumNum, conf.ThemeNum,
			)
			sendSlackAlert(msg)
			log.Println("🚨 Slack 알림 전송됨:", msg)
		}
	}
}

/* ===== 랜덤 폴링 계산 ===== */
func randomPollDuration(base time.Duration, ratio float64) time.Duration {
	offset := (rand.Float64()*2 - 1) * ratio
	adjusted := float64(base) * (1 + offset)
	return time.Duration(adjusted)
}

/* ===== main ===== */
func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("🎬 KeyEscape 여러 테마 병렬 모니터링 시작 (%v마다 확인)\n", pollInterval)
	log.Printf("⏰ 모니터링 시간대: %02d시 ~ %02d시\n", monitorStartHour, monitorEndHour)

	for {
		var wg sync.WaitGroup

		for _, conf := range themes {
			themeName := fetchThemeName(conf)

			// ✅ CustomDates 있으면 그것만, 없으면 targetDates 사용
			var datesToUse []string
			if len(conf.CustomDates) > 0 {
				datesToUse = conf.CustomDates
				log.Printf("🎯 [%s] 커스텀 날짜 사용: %v\n", themeName, conf.CustomDates)
			} else {
				datesToUse = targetDates
				log.Printf("📅 [%s] 기본 날짜 사용: %v\n", themeName, targetDates)
			}

			for _, date := range datesToUse {
				wg.Add(1)
				go monitorThemeDate(conf, themeName, date, &wg)
			}
		}

		wg.Wait()
		sleepDur := randomPollDuration(pollInterval, randomOffsetRatio)
		log.Printf("🌀 모든 테마/날짜 조회 완료. 다음 루프까지 대기 중... (sleep=%.1fs)\n", sleepDur.Seconds())
		time.Sleep(sleepDur)
	}
}
