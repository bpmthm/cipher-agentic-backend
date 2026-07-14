package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/joho/godotenv"
)

type PortInfo struct {
	Port int    `json:"port"`
	Name string `json:"name"`
	PID  int    `json:"pid"`
	Type string `json:"type"`
}

type SystemStatus struct {
	Port8080Occupied bool       `json:"port_8080_occupied"`
	CurrentApp       string     `json:"current_app"`
	LastAction       string     `json:"last_action"`
	LastReason       string     `json:"last_reason"`
	CodeSuggestion   string     `json:"code_suggestion"`
	PatchCode        string     `json:"patch_code"`
	UpdatedAt        string     `json:"updated_at"`
	ActivePorts      []PortInfo `json:"active_ports"`
	// Sensor Telemetri & Git (v1.0)
	GitBranch      string `json:"git_branch"`
	GitStatus      string `json:"git_status"`
	RamUsage       string `json:"ram_usage"`
	CpuTemp        string `json:"cpu_temp"`
	SsdUsage       string `json:"ssd_usage"`
	LatestPatchLog string `json:"latest_patch_log"`
	// --- INDIKATOR BARU DUAL AGENT (ZHIPU) ---
	ZhipuReason     string `json:"zhipu_reason"`
	ZhipuAction     string `json:"zhipu_action"`
	ZhipuSuggestion string `json:"zhipu_suggestion"`
	ZhipuPatchCode  string `json:"zhipu_patch_code"`
}

type ExecutePayload struct {
	Action string `json:"action"`
	Target string `json:"target"`
	Patch  string `json:"patch"`
}

var (
	currentStatus SystemStatus
	statusMutex   sync.Mutex
)

type GroqMessage struct {
	Role, Content string `json:"role"`
}
type GroqRequest struct {
	Model          string              `json:"model"`
	Messages       []map[string]string `json:"messages"`
	ResponseFormat map[string]string   `json:"response_format"`
}
type GroqResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

type AIDecision struct {
	Action         string `json:"action"`
	Target         string `json:"target"`
	Reason         string `json:"reason"`
	CodeSuggestion string `json:"code_suggestion"`
	PatchCode      string `json:"patch_code"`
}

// === KUMPULAN FUNGSI SENSOR FEDORA LINUX ASLI ===

func getGitDetails() (string, string) {
	cmdBranch := exec.Command("git", "branch", "--show-current")
	var outBranch bytes.Buffer
	cmdBranch.Stdout = &outBranch
	_ = cmdBranch.Run()
	branch := strings.TrimSpace(outBranch.String())
	if branch == "" {
		branch = "not_a_repo"
	}

	cmdStatus := exec.Command("git", "status", "--porcelain")
	var outStatus bytes.Buffer
	cmdStatus.Stdout = &outStatus
	_ = cmdStatus.Run()
	statusLines := strings.Split(strings.TrimSpace(outStatus.String()), "\n")

	uncommitted := 0
	for _, line := range statusLines {
		if strings.TrimSpace(line) != "" {
			uncommitted++
		}
	}

	statusStr := "CLEAN (0 UNCOMMITTED)"
	if uncommitted > 0 {
		statusStr = fmt.Sprintf("UNCLEAN (%d CHANGES)", uncommitted)
	}

	return branch, statusStr
}

func getRamUsage() string {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return "0.0%"
	}
	defer file.Close()

	var memTotal, memAvailable float64
	var label string
	var value float64

	for {
		_, err := fmt.Fscanf(file, "%s %f kB\n", &label, &value)
		if err != nil {
			break
		}
		if label == "MemTotal:" {
			memTotal = value
		}
		if label == "MemAvailable:" {
			memAvailable = value
		}
	}

	if memTotal == 0 {
		return "0.0%"
	}
	usedMem := memTotal - memAvailable
	percent := (usedMem / memTotal) * 100
	return fmt.Sprintf("%.1f%%", percent)
}

func getCpuTemp() string {
	data, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp")
	if err != nil {
		return "0.0°C"
	}
	tempRaw := strings.TrimSpace(string(data))
	tempInt, err := strconv.Atoi(tempRaw)
	if err != nil {
		return "0.0°C"
	}
	return fmt.Sprintf("%.1f°C", float64(tempInt)/1000.0)
}

func getSsdUsage() string {
	var stat syscall.Statfs_t
	wd, err := os.Getwd()
	if err != nil {
		wd = "/"
	}
	err = syscall.Statfs(wd, &stat)
	if err != nil {
		return "0.0%"
	}

	all := stat.Blocks * uint64(stat.Bsize)
	free := stat.Bavail * uint64(stat.Bsize)
	used := all - free

	if all == 0 {
		return "0.0%"
	}
	percent := (float64(used) / float64(all)) * 100
	return fmt.Sprintf("%.1f%%", percent)
}

// === FUNGSI LOW-LEVEL ===
func isPortOccupied(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	l.Close()
	return false
}

func getPIDByPort(port int) (int, string, error) {
	cmd := exec.Command("lsof", "-t", "-P", "-n", fmt.Sprintf("-i:%d", port))
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return 0, "", err
	}
	pids := strings.Split(strings.TrimSpace(out.String()), "\n")
	pid, _ := strconv.Atoi(pids[0])
	nameCmd := exec.Command("ps", "-p", pids[0], "-o", "comm=")
	var nameOut bytes.Buffer
	nameCmd.Stdout = &nameOut
	_ = nameCmd.Run()
	return pid, strings.TrimSpace(nameOut.String()), nil
}

func killProcessByPID(pid int) error {
	return exec.Command("kill", "-9", strconv.Itoa(pid)).Run()
}

// === DETEKSI TECH STACK DETERMINISTIK ===
func detectTechStack() string {
	var stacks []string
	filesToCheck := map[string]string{
		"../package.json":      "Node.js/JavaScript (React/Vite)",
		"../go.mod":            "Go (Golang Backend)",
		"../requirements.txt":  "Python Environment",
		"../package-lock.json": "NPM Ecosystem",
		"../vite.config.js":    "Vite Frontend Bundler",
	}

	for file, label := range filesToCheck {
		if _, err := os.Stat(file); err == nil {
			stacks = append(stacks, label)
		}
	}

	if len(stacks) == 0 {
		return "Generic/Unknown Stack (Plain JS/HTML/CSS)"
	}
	return strings.Join(stacks, ", ")
}

// === AGENT 1: GROQ ROUTER (DENGAN FAILOVER OTOMATIS) ===
func askGroqRouter(systemPrompt, userContent string) AIDecision {
	client := &http.Client{Timeout: 4 * time.Second} // Mempertahankan fitur perlindungan timeout lo, Pi!
	apiKey := os.Getenv("GROQ_API_KEY")
	reqPayload := map[string]interface{}{
		"model": "llama-3.1-8b-instant",
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userContent},
		},
		"response_format": map[string]string{"type": "json_object"},
	}
	jsonData, _ := json.Marshal(reqPayload)
	req, _ := http.NewRequest("POST", "https://api.groq.com/openai/v1/chat/completions", bytes.NewBuffer(jsonData))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(req)
	if err != nil {
		// FAILOVER: Jika internet down/RTO, langsung lempar ke Ollama lokal!
		return askOllamaLocal(systemPrompt, userContent)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var groqResp GroqResponse
	json.Unmarshal(body, &groqResp)

	var dec AIDecision
	if len(groqResp.Choices) > 0 {
		json.Unmarshal([]byte(groqResp.Choices[0].Message.Content), &dec)
	}
	return dec
}

func askZhipuRouter(systemPrompt, userContent string) AIDecision {
	// Bikin custom transport buat bypass hambatan handshake TLS internasional
	customTransport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // Bypass strict SSL check lokal
	}

	client := &http.Client{
		Timeout:   8 * time.Second,
		Transport: customTransport,
	}
	apiKey := os.Getenv("ZHIPU_API_KEY")

	reqPayload := map[string]interface{}{
		"model": "GLM-4.7-Flash",
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userContent},
		},
	}
	jsonData, _ := json.Marshal(reqPayload)

	req, _ := http.NewRequest("POST", "https://api.bigmodel.cn/paas/v4/chat/completions", bytes.NewBuffer(jsonData))

	// === INJEKSI HEADER ANTI-BLOCKING ISP ===
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Connection", "close") // Paksa close biar gak ada TCP pool yang nyangkut

	var dec AIDecision
	resp, err := client.Do(req)
	if err != nil {
		// === TAKTIK CADANGAN: KONEKSI TIMEOUT/GANTUNG? LEMPAR LANGSUNG KE OLLAMA LOKAL! ===
		fmt.Println("⚠️ [ZHIPU RTO/ERR]: Jaringan ke China macet, Pi. Mengalihkan Deep Audit ke Ollama (Qwen)...")
		dec = askOllamaLocal(systemPrompt, userContent)
		// Kita injeksi catatan kecil biar lo tau di UI kalau ini hasil Ollama
		dec.Reason = "🚨 [FALLBACK LOKAL] " + dec.Reason
		return dec
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyErr, _ := io.ReadAll(resp.Body)
		fmt.Printf("❌ [ZHIPU API ERROR] Status: %d, Response: %s\n", resp.StatusCode, string(bodyErr))
		return AIDecision{Reason: fmt.Sprintf("Zhipu API menolak request (Status: %d).", resp.StatusCode)}
	}

	body, _ := io.ReadAll(resp.Body)
	var zhipuResp GroqResponse
	json.Unmarshal(body, &zhipuResp)

	if len(zhipuResp.Choices) > 0 {
		content := strings.TrimSpace(zhipuResp.Choices[0].Message.Content)

		content = strings.TrimPrefix(content, "```json")
		content = strings.TrimSuffix(content, "```")
		content = strings.TrimSpace(content)

		if err := json.Unmarshal([]byte(content), &dec); err != nil {
			// Jika format JSON Zhipu berantakan, lempar juga ke Ollama
			return askOllamaLocal(systemPrompt, userContent)
		}
	}
	return dec
}

type OllamaResponse struct {
	Model     string    `json:"model"`
	CreatedAt time.Time `json:"created_at"`
	Message   struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
	Done bool `json:"done"`
}

// === ROUTER AI CADANGAN: OLLAMA LOKAL (OFFLINE-FIRST) ===
func askOllamaLocal(systemPrompt, userContent string) AIDecision {
	fmt.Println("⚠️ KONEKSI UTAMA DOWN / TIMEOUT. MENGALIHKAN SCANNING KE OLLAMA (QWEN LOKAL)...")

	reqPayload := map[string]interface{}{
		"model": "qwen2.5-coder:3b",
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userContent},
		},
		"stream": false,
		"options": map[string]interface{}{
			"temperature": 0.2,
		},
	}

	jsonData, _ := json.Marshal(reqPayload)
	resp, err := http.Post("http://127.0.0.1:11434/api/chat", "application/json", bytes.NewBuffer(jsonData))
	if err != nil {
		fmt.Println("❌ GAGAL MENGIKUTI JALUR OLLAMA: Periksa apakah 'ollama serve' jalan.")
		return AIDecision{Action: "CODE_SECURE", Reason: "Gagal terhubung ke Ollama Lokal. Pastikan service Ollama menyala."}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var ollamaResp OllamaResponse
	if err := json.Unmarshal(body, &ollamaResp); err != nil {
		return AIDecision{Action: "CODE_SECURE", Reason: "Gagal membaca format response dari Ollama."}
	}

	var dec AIDecision
	content := strings.TrimSpace(ollamaResp.Message.Content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)

	if err := json.Unmarshal([]byte(content), &dec); err != nil {
		return AIDecision{
			Action: "CODE_ERROR",
			Target: "test.js",
			Reason: "Qwen lokal sukses merespon tapi gagal memformat JSON secara presisi.",
		}
	}
	return dec
}

// === HANDLER API ===
func statusHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")
	statusMutex.Lock()
	json.NewEncoder(w).Encode(currentStatus)
	statusMutex.Unlock()
}

func executeHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

	if r.Method == "OPTIONS" {
		w.WriteHeader(http.StatusOK)
		return
	}

	var req ExecutePayload
	json.NewDecoder(r.Body).Decode(&req)

	statusMutex.Lock()
	if req.Action == "KILL_PORT" {
		port, _ := strconv.Atoi(req.Target)
		pid, _, _ := getPIDByPort(port)
		if pid > 0 {
			killProcessByPID(pid)
		}
		currentStatus.LastAction = "SUCCESS_KILL"
		currentStatus.LastReason = "Ancaman port berhasil dieksekusi mati secara manual oleh Admin."
		currentStatus.PatchCode = ""
	} else if req.Action == "APPLY_PATCH" {
		f, err := os.OpenFile("../test.js", os.O_WRONLY|os.O_TRUNC, 0644)
		if err == nil {
			f.WriteString(req.Patch)
			f.Close()
		}

		wd, _ := os.Getwd()
		folderName := filepath.Base(wd)

		currentStatus.LastAction = "PATCH_APPLIED"
		shortReason := currentStatus.LastReason
		if len(shortReason) > 60 {
			shortReason = shortReason[:57] + "..."
		}

		currentStatus.LastReason = "Kode berhasil di-overwrite dan diperbaiki secara total."
		currentStatus.LatestPatchLog = fmt.Sprintf("SUCCESS_PATCH: Telah memperbaiki file '../test.js' di folder '%s'. Merubah kode karena: %s", folderName, shortReason)
		currentStatus.PatchCode = ""
		currentStatus.ZhipuReason = "" // Clear brain pasca patch
		currentStatus.ZhipuSuggestion = ""
	}
	statusMutex.Unlock()

	if req.Action == "INITIATE_SCAN" {
		go func() {
			filePath := "../test.js"
			codeContent, _ := os.ReadFile(filePath)
			contentStr := strings.TrimSpace(string(codeContent))
			fileName := filepath.Base(filePath)

			// === LANGKAH KRUSIAL: CLEAR TOTAL STATE LAMA BIAR GA NYANGKUT ===
			statusMutex.Lock()
			currentStatus.LastAction = "ANALYZING"
			currentStatus.LastReason = "Sedang memindai arsitektur kode via Agen AI..."
			currentStatus.CodeSuggestion = ""
			currentStatus.PatchCode = ""
			currentStatus.ZhipuReason = ""
			currentStatus.ZhipuSuggestion = ""
			statusMutex.Unlock()

			detectedStack := detectTechStack()

			prompt := fmt.Sprintf(`Lu adalah AI Code Reviewer taktis untuk file "%s" di lingkungan %s.
			Review kode ini dengan bahasa gaul lo-gue yang santai tapi kritis.
			Lu WAJIB mengembalikan data dalam format JSON murni dengan key yang tepat. Ikuti skema ini secara mutlak:
			{
  				"action": "CODE_ERROR",
  				"target": "%s",
  				"reason": "Jelaskan ringkas apa masalah/bug di file %s ini (HANYA teks penjelasan, dilarang keras memasukkan potongan kode di sini).",
  				"code_suggestion": "Tulis potongan contoh kodingan javascript perbaikan yang rapi untuk dicopas manual (HANYA berisi kode, jangan ada teks penjelasan lagi di field ini).",
  				"patch_code": "Tulis ulang seluruh isi file %s yang sudah diperbaiki secara total dari awal sampai akhir tanpa markdown backticks."
			}
			Pastikan field "patch_code" dan "code_suggestion" terisi kode valid, jangan biarkan kosong!`, fileName, detectedStack, fileName, fileName, fileName)

			var wg sync.WaitGroup
			var groqDec AIDecision
			var zhipuDec AIDecision

			wg.Add(2)
			go func() {
				defer wg.Done()
				groqDec = askGroqRouter(prompt, contentStr)
			}()
			go func() {
				defer wg.Done()
				zhipuDec = askZhipuRouter(prompt, contentStr)
			}()
			wg.Wait()

			statusMutex.Lock()
	// Mapping hasil Groq (Fast Log)
	currentStatus.LastAction = groqDec.Action
	currentStatus.LastReason = groqDec.Reason
	currentStatus.CodeSuggestion = groqDec.CodeSuggestion
	currentStatus.PatchCode = groqDec.PatchCode

	// Mapping hasil Zhipu / Ollama Fallback (Deep Audit)
	currentStatus.ZhipuAction = zhipuDec.Action // Pastiin field Action dari Zhipu ikut kesimpan
	currentStatus.ZhipuReason = zhipuDec.Reason
	currentStatus.ZhipuSuggestion = zhipuDec.CodeSuggestion
	currentStatus.ZhipuPatchCode = zhipuDec.PatchCode // <-- Kunci di sini!
	statusMutex.Unlock()
		}()
	}
}

func main() {
	_ = godotenv.Load()
	watchFile := "../test.js"
	_, _ = os.OpenFile(watchFile, os.O_CREATE|os.O_RDWR, 0644)

	http.HandleFunc("/api/status", statusHandler)
	http.HandleFunc("/api/execute", executeHandler)
	go func() { _ = http.ListenAndServe(":8081", nil) }()

	fmt.Println("▒▓ CIPHER v2.0 (Dual-Agent Hybrid AI Core Aktif) ▓▒")
	var lastModified time.Time
	if info, err := os.Stat(watchFile); err == nil {
		lastModified = info.ModTime()
	}
	targetPort, watchList := 8080, []int{5173, 8081, 3306, 5432, 8080}

	for {
		occupied := isPortOccupied(targetPort)
		var scannedPorts []PortInfo

		for _, p := range watchList {
			pid, name, err := getPIDByPort(p)
			if err == nil && pid > 0 {
				pType := "PROJECT"
				if p == 3306 || p == 5432 {
					pType = "SYSTEM"
				}
				if p == 8080 {
					pType = "WATCH"
				}
				scannedPorts = append(scannedPorts, PortInfo{Port: p, Name: name, PID: pid, Type: pType})
			} else if p == 8080 {
				scannedPorts = append(scannedPorts, PortInfo{Port: p, Name: "idle", PID: 0, Type: "WATCH"})
			}
		}

		gitBranch, gitStatus := getGitDetails()
		ram := getRamUsage()
		temp := getCpuTemp()
		ssd := getSsdUsage()

		statusMutex.Lock()
		currentStatus.Port8080Occupied = occupied
		currentStatus.ActivePorts = scannedPorts
		currentStatus.UpdatedAt = time.Now().Format("15:04:05")
		currentStatus.GitBranch = gitBranch
		currentStatus.GitStatus = gitStatus
		currentStatus.RamUsage = ram
		currentStatus.CpuTemp = temp
		currentStatus.SsdUsage = ssd
		statusMutex.Unlock()

		if occupied && currentStatus.LastAction != "KILL_PORT" && currentStatus.LastAction != "SUCCESS_KILL" {
			pid, name, err := getPIDByPort(targetPort)
			if err == nil {
				statusMutex.Lock()
				currentStatus.CurrentApp = name
				statusMutex.Unlock()
				prompt := `Lu System Orchestrator CIPHER. Kembalikan JSON: {"action": "KILL_PORT", "target": "8080", "reason": "bahasa gaul lo-gue singkat", "patch_code": ""}`
				dec := askGroqRouter(prompt, fmt.Sprintf("Port %d diblock %s PID %d", targetPort, name, pid))

				statusMutex.Lock()
				currentStatus.LastAction = dec.Action
				currentStatus.LastReason = dec.Reason
				statusMutex.Unlock()
			}
		}

		if info, err := os.Stat(watchFile); err == nil {
			if info.ModTime().After(lastModified) {
				lastModified = info.ModTime()
				codeContent, _ := os.ReadFile(watchFile)
				contentStr := strings.TrimSpace(string(codeContent))

				statusMutex.Lock()
				if contentStr == "" {
					currentStatus.LastAction = "CODE_SECURE"
					currentStatus.LastReason = "File kosong, aman bos."
					currentStatus.LatestPatchLog = ""
				} else {
					currentStatus.LastAction = "CODE_CHANGED"
					currentStatus.LastReason = "💾 Perubahan kode terdeteksi secara real-time. Menunggu otorisasi Admin untuk memulai pemindaian AI..."
				}
				currentStatus.PatchCode = ""
				currentStatus.ZhipuReason = ""
				currentStatus.ZhipuSuggestion = ""
				statusMutex.Unlock()
			}
		}
		time.Sleep(1 * time.Second)
	}
}
