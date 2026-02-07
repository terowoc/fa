package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"
)

type Stats struct {
	ID       int `json:"id"`
	JobID    int `json:"job_id"`
	Requests int `json:"requests"`
	Failed   int `json:"failed"`
	Success  int `json:"success"`
}

type Job struct {
	ID        int    `json:"id"`
	URL       string `json:"url"`
	Time      int    `json:"time"`
	Status    bool   `json:"status"`
	CreatedAt string `json:"created_at"`
	Stats     Stats  `json:"stats"`
}

type BenchmarkResult struct {
	TotalRequests int
	SuccessCount  int
	FailedCount   int
	RPS           float64
	AvgLatency    float64
	Output        string
}

type Config struct {
	AppURL         string
	PollInterval   time.Duration
	MinConcurrency int
	MinRequests    int
	HttpBenchPath  string
}

type JobRunner struct {
	cmd            *exec.Cmd
	jobID          int
	startTime      time.Time
	config         Config
	cancelChan     chan struct{}
	resultChan     chan *BenchmarkResult
	statsTicker    *time.Ticker
	finalResult    *BenchmarkResult
	isCompleted    bool
	lastReported   *BenchmarkResult // Track last reported stats for incremental updates
	currentStats   *BenchmarkResult // Track current running stats
	statsLock      sync.Mutex       // Protect concurrent access to stats
}

func fetchJobs(appURL string) ([]Job, error) {
	jobsURL := fmt.Sprintf("%s/jobs", appURL)

	resp, err := http.Get(jobsURL)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch jobs: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var jobs []Job
	if err := json.Unmarshal(body, &jobs); err != nil {
		return nil, fmt.Errorf("failed to parse JSON: %w", err)
	}

	return jobs, nil
}

func reportJobResult(appURL string, jobID int, result *BenchmarkResult) error {
	reportURL := fmt.Sprintf("%s/jobs/%d/stats", appURL, jobID)

	payload := map[string]any{
		"requests": result.TotalRequests,
		"success":  result.SuccessCount,
		"failed":   result.FailedCount,
		"rps":      result.RPS,
		"latency":  result.AvgLatency,
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal result: %w", err)
	}

	resp, err := http.Post(reportURL, "application/json", bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to send result: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("unexpected status code %d: %s", resp.StatusCode, string(body))
	}

	log.Printf("Job %d results reported successfully", jobID)
	return nil
}

func watchJobs(config Config) {
	ticker := time.NewTicker(config.PollInterval)
	defer ticker.Stop()

	log.Printf("Starting to watch %s/jobs every %v", config.AppURL, config.PollInterval)

	// Track current job ID across polling intervals
	var currentJobID int

	// Initial fetch
	currentJobID = processJobs(config, currentJobID)

	for range ticker.C {
		currentJobID = processJobs(config, currentJobID)
	}
}

func runJobBackground(job Job, config Config) *JobRunner {
	// Sanitize URL
	job.URL = strings.TrimSpace(job.URL)

	log.Printf("Job ID %d - Starting background benchmark for URL: %s", job.ID, job.URL)

	// Determine concurrency and requests
	concurrency := config.MinConcurrency
	duration := job.Time

	// Build http_bench command
	args := []string{
		"-c", strconv.Itoa(concurrency),
		"-m", "GET",
		"-t", "5",
	}

	if duration > 0 {
		args = append(args, "-d", fmt.Sprintf("%ds", duration))
	}

	// Add URL
	args = append(args, job.URL)

	// Create command
	cmd := exec.Command(config.HttpBenchPath, args...)

	// Create pipes for real-time output parsing
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		log.Printf("Job ID %d - Failed to create stdout pipe: %v", job.ID, err)
		return nil
	}

	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		log.Printf("Job ID %d - Failed to create stderr pipe: %v", job.ID, err)
		return nil
	}

	log.Printf("Executing: %s %s", config.HttpBenchPath, strings.Join(args, " "))

	// Start the command in background
	if err := cmd.Start(); err != nil {
		log.Printf("Job ID %d - Failed to start benchmark: %v", job.ID, err)
		return nil
	}

	// Create job runner
	runner := &JobRunner{
		cmd:          cmd,
		jobID:        job.ID,
		startTime:    time.Now(),
		config:       config,
		cancelChan:   make(chan struct{}),
		resultChan:   make(chan *BenchmarkResult, 1),
		statsTicker:  time.NewTicker(10 * time.Second),
		currentStats: &BenchmarkResult{},
	}

	// Start goroutine to parse stdout in real-time
	go runner.parseOutputStream(stdoutPipe, false)

	// Start goroutine to parse stderr in real-time
	go runner.parseOutputStream(stderrPipe, true)

	// Start goroutine to wait for completion and manage lifecycle
	go func() {
		// Wait for command to complete
		cmd.Wait()

		// Mark as completed and parse final output if needed
		runner.statsLock.Lock()
		runner.isCompleted = true

		// Parse complete output for final stats like RPS and latency
		if runner.currentStats.Output != "" {
			finalResult := parseBenchmarkOutput(runner.currentStats.Output)

			// Use parsed totals if they're more accurate than our counted ones
			if finalResult.TotalRequests > 0 {
				runner.currentStats.TotalRequests = finalResult.TotalRequests
				runner.currentStats.SuccessCount = finalResult.SuccessCount
				runner.currentStats.FailedCount = finalResult.FailedCount
			}

			// Always use parsed RPS and latency from summary
			runner.currentStats.RPS = finalResult.RPS
			runner.currentStats.AvgLatency = finalResult.AvgLatency

			runner.finalResult = runner.currentStats
		} else {
			runner.finalResult = runner.currentStats
		}

		runner.statsLock.Unlock()

		log.Printf("Job ID %d - Benchmark completed: Total: %d, Success: %d, Failed: %d, RPS: %.2f, Latency: %.2f ms",
			job.ID, runner.finalResult.TotalRequests, runner.finalResult.SuccessCount,
			runner.finalResult.FailedCount, runner.finalResult.RPS, runner.finalResult.AvgLatency)

		runner.resultChan <- runner.finalResult
	}()

	// Start goroutine to send periodic progress updates
	go func() {
		for {
			select {
			case <-runner.statsTicker.C:
				// Get current stats snapshot
				runner.statsLock.Lock()
				currentStats := &BenchmarkResult{
					TotalRequests: runner.currentStats.TotalRequests,
					SuccessCount:  runner.currentStats.SuccessCount,
					FailedCount:   runner.currentStats.FailedCount,
					RPS:           runner.currentStats.RPS,
					AvgLatency:    runner.currentStats.AvgLatency,
				}
				runner.statsLock.Unlock()

				// Calculate incremental stats (delta since last report)
				incrementalStats := runner.getIncrementalStats(currentStats)

				// Send stats even if zero (API needs to know we're still running)
				elapsed := time.Since(runner.startTime).Seconds()
				log.Printf("Job ID %d - Progress update: +%d requests (+%d success, +%d failed), %.0f sec elapsed",
					job.ID, incrementalStats.TotalRequests, incrementalStats.SuccessCount,
					incrementalStats.FailedCount, elapsed)

				if err := reportJobResult(config.AppURL, job.ID, incrementalStats); err != nil {
					log.Printf("Job ID %d - Failed to send progress update: %v", job.ID, err)
				}

			case <-runner.cancelChan:
				// Job stopped by empty job response
				return
			}
		}
	}()

	return runner
}

func parseBenchmarkOutput(output string) *BenchmarkResult {
	result := &BenchmarkResult{
		Output: output,
	}

	// Parse status code distribution to get success/failed counts
	// Format: [200]	999 responses
	statusCodeRegex := regexp.MustCompile(`\[(\d+)\]\s+(\d+)\s+responses?`)
	matches := statusCodeRegex.FindAllStringSubmatch(output, -1)

	for _, match := range matches {
		if len(match) > 2 {
			statusCode, _ := strconv.Atoi(match[1])
			count, _ := strconv.Atoi(match[2])

			result.TotalRequests += count

			// 2xx status codes are success
			if statusCode >= 200 && statusCode < 300 {
				result.SuccessCount += count
			} else {
				result.FailedCount += count
			}
		}
	}

	// Count failed requests from WARN messages
	// Format: [2026-02-07 19:23:18][WARN][177047419800] request #1 failed: ...
	failedRequestRegex := regexp.MustCompile(`\[WARN\].*request #\d+ failed:`)
	failedMatches := failedRequestRegex.FindAllString(output, -1)
	failedCount := len(failedMatches)

	if failedCount > 0 {
		result.FailedCount += failedCount
		result.TotalRequests += failedCount
		log.Printf("Detected %d failed requests from WARN messages", failedCount)
	}

	// Parse RPS
	if match := regexp.MustCompile(`Requests/sec:\s+([\d.]+)`).FindStringSubmatch(output); len(match) > 1 {
		result.RPS, _ = strconv.ParseFloat(match[1], 64)
	}

	// Parse average latency (convert from seconds to milliseconds)
	// Format: Average:	0.1260 secs
	if match := regexp.MustCompile(`Average:\s+([\d.]+)\s*secs?`).FindStringSubmatch(output); len(match) > 1 {
		avgSeconds, _ := strconv.ParseFloat(match[1], 64)
		result.AvgLatency = avgSeconds * 1000 // Convert to milliseconds
	}

	return result
}

// parseOutputStream reads http_bench output line by line and updates stats in real-time
func (jr *JobRunner) parseOutputStream(pipe io.Reader, isStderr bool) {
	scanner := bufio.NewScanner(pipe)
	var outputBuffer bytes.Buffer

	// Regex patterns for periodic stats output from modified http_bench
	statsPattern := regexp.MustCompile(`\[STATS\] Total: (\d+), Success: (\d+), Failed: (\d+), RPS: (\d+)`)
	statusPattern := regexp.MustCompile(`\[STATUS\] \[(\d+)\]\s+(\d+) responses`)

	// Also keep old patterns for final summary
	summaryStatusPattern := regexp.MustCompile(`\[(\d+)\]\s+(\d+)\s+responses?`)
	failedPattern := regexp.MustCompile(`\[WARN\].*request #\d+ failed:`)

	for scanner.Scan() {
		line := scanner.Text()
		outputBuffer.WriteString(line + "\n")

		// Parse periodic [STATS] output from modified http_bench
		if matches := statsPattern.FindStringSubmatch(line); len(matches) > 4 {
			total, _ := strconv.Atoi(matches[1])
			success, _ := strconv.Atoi(matches[2])
			failed, _ := strconv.Atoi(matches[3])
			rps, _ := strconv.Atoi(matches[4])

			jr.statsLock.Lock()
			jr.currentStats.TotalRequests = total
			jr.currentStats.SuccessCount = success
			jr.currentStats.FailedCount = failed
			jr.currentStats.RPS = float64(rps)
			jr.statsLock.Unlock()

			log.Printf("Job ID %d - Parsed periodic stats: Total=%d, Success=%d, Failed=%d",
				jr.jobID, total, success, failed)
		}

		// Parse [STATUS] output from periodic stats
		if matches := statusPattern.FindStringSubmatch(line); len(matches) > 2 {
			statusCode, _ := strconv.Atoi(matches[1])
			count, _ := strconv.Atoi(matches[2])

			jr.statsLock.Lock()
			if statusCode >= 200 && statusCode < 300 {
				jr.currentStats.SuccessCount = count
			} else {
				jr.currentStats.FailedCount = count
			}
			jr.statsLock.Unlock()
		}

		// Parse final summary format (fallback)
		if matches := summaryStatusPattern.FindStringSubmatch(line); len(matches) > 2 {
			statusCode, _ := strconv.Atoi(matches[1])
			count, _ := strconv.Atoi(matches[2])

			jr.statsLock.Lock()
			jr.currentStats.TotalRequests += count
			if statusCode >= 200 && statusCode < 300 {
				jr.currentStats.SuccessCount += count
			} else {
				jr.currentStats.FailedCount += count
			}
			jr.statsLock.Unlock()
		}

		// Parse failed requests from WARN messages (real-time)
		if failedPattern.MatchString(line) {
			jr.statsLock.Lock()
			jr.currentStats.FailedCount++
			jr.currentStats.TotalRequests++
			jr.statsLock.Unlock()
		}
	}

	// Store complete output for final parsing
	if !isStderr {
		jr.statsLock.Lock()
		jr.currentStats.Output = outputBuffer.String()
		jr.statsLock.Unlock()
	}
}

func (jr *JobRunner) Stop() {
	if jr.cmd != nil && jr.cmd.Process != nil {
		log.Printf("Job ID %d - Stopping benchmark process (PID: %d)", jr.jobID, jr.cmd.Process.Pid)

		// Try graceful termination first
		if err := jr.cmd.Process.Signal(os.Interrupt); err != nil {
			log.Printf("Job ID %d - Failed to send interrupt signal: %v, forcing kill", jr.jobID, err)
			jr.cmd.Process.Kill()
		} else {
			// Wait briefly for graceful shutdown
			time.Sleep(1 * time.Second)
			// Force kill if still running
			jr.cmd.Process.Kill()
		}

		log.Printf("Job ID %d - Benchmark process stopped", jr.jobID)
	}
	if jr.statsTicker != nil {
		jr.statsTicker.Stop()
	}
	if jr.cancelChan != nil {
		close(jr.cancelChan)
	}
}

// getIncrementalStats returns the difference between current and last reported stats
func (jr *JobRunner) getIncrementalStats(current *BenchmarkResult) *BenchmarkResult {
	if jr.lastReported == nil {
		// First report, return current stats
		jr.lastReported = &BenchmarkResult{
			TotalRequests: current.TotalRequests,
			SuccessCount:  current.SuccessCount,
			FailedCount:   current.FailedCount,
			RPS:           current.RPS,
			AvgLatency:    current.AvgLatency,
		}
		return current
	}

	// Calculate incremental stats
	incremental := &BenchmarkResult{
		TotalRequests: current.TotalRequests - jr.lastReported.TotalRequests,
		SuccessCount:  current.SuccessCount - jr.lastReported.SuccessCount,
		FailedCount:   current.FailedCount - jr.lastReported.FailedCount,
		RPS:           current.RPS,       // RPS is instantaneous, not cumulative
		AvgLatency:    current.AvgLatency, // Latency is average, not cumulative
	}

	// Update last reported
	jr.lastReported = &BenchmarkResult{
		TotalRequests: current.TotalRequests,
		SuccessCount:  current.SuccessCount,
		FailedCount:   current.FailedCount,
		RPS:           current.RPS,
		AvgLatency:    current.AvgLatency,
	}

	return incremental
}

func processJobs(config Config, currentJobID int) int {
	var activeRunner *JobRunner

	for {
		jobs, err := fetchJobs(config.AppURL)
		if err != nil {
			log.Printf("Error fetching jobs: %v", err)
			return currentJobID
		}

		if len(jobs) == 0 {
			// Empty job response - stop any running benchmark and send final incremental results
			if activeRunner != nil {
				log.Println("Empty job response - stopping benchmark and sending final incremental results")

				// Calculate and send final incremental stats before stopping
				if activeRunner.finalResult != nil {
					// Get incremental stats since last report
					incrementalStats := activeRunner.getIncrementalStats(activeRunner.finalResult)

					log.Printf("Job ID %d - Final Incremental Stats: +%d requests (+%d success, +%d failed), RPS: %.2f, Avg Latency: %.2f ms",
						activeRunner.jobID, incrementalStats.TotalRequests, incrementalStats.SuccessCount,
						incrementalStats.FailedCount, incrementalStats.RPS, incrementalStats.AvgLatency)

					if err := reportJobResult(config.AppURL, activeRunner.jobID, incrementalStats); err != nil {
						log.Printf("Job ID %d - Failed to send final results: %v", activeRunner.jobID, err)
					} else {
						log.Printf("Job ID %d - Final results reported successfully", activeRunner.jobID)
					}
				} else if activeRunner.isCompleted {
					log.Printf("Job ID %d - Benchmark completed but no results available", activeRunner.jobID)
				} else {
					log.Printf("Job ID %d - Benchmark stopped before completion", activeRunner.jobID)
				}

				// Now stop the process
				activeRunner.Stop()
				activeRunner = nil
				currentJobID = 0
			}

			if currentJobID != 0 {
				log.Println("Job completed")
			} else {
				log.Println("No jobs available")
			}
			return currentJobID
		}

		// API returns only 1 job or empty array, extract the single job
		job := jobs[0]

		// If it's the same job, continue (benchmark still running in background)
		if job.ID == currentJobID {
			continue
		}

		// New job received - stop previous job if running
		if activeRunner != nil {
			log.Printf("New job received while previous job running - stopping job %d", activeRunner.jobID)
			activeRunner.Stop()
			activeRunner = nil
		}

		// Start new job
		currentJobID = job.ID
		log.Println("New job received:")
		log.Printf("Job ID: %d, URL: %s, Status: %v, Time: %d sec",
			job.ID, job.URL, job.Status, job.Time)

		// Run the job in background
		activeRunner = runJobBackground(job, config)

		// Continue loop to poll for job status
	}
}

func loadConfig() (Config, error) {
	// Load .env file
	if err := godotenv.Load(); err != nil {
		log.Println("Warning: .env file not found, using system environment variables")
	}

	config := Config{}

	// Get APP_URL from environment
	config.AppURL = os.Getenv("APP_URL")
	if config.AppURL == "" {
		return config, fmt.Errorf("APP_URL environment variable is required")
	}

	// Get polling interval from environment (default: 10 seconds)
	pollIntervalStr := os.Getenv("POLL_INTERVAL")
	if pollIntervalStr == "" {
		pollIntervalStr = "10"
	}
	pollIntervalSec, err := strconv.Atoi(pollIntervalStr)
	if err != nil {
		return config, fmt.Errorf("invalid POLL_INTERVAL value: %w", err)
	}
	config.PollInterval = time.Duration(pollIntervalSec) * time.Second

	// Get minimum concurrency (default: 10)
	minConcurrencyStr := os.Getenv("MIN_CONCURRENCY")
	if minConcurrencyStr == "" {
		minConcurrencyStr = "10"
	}
	config.MinConcurrency, err = strconv.Atoi(minConcurrencyStr)
	if err != nil {
		return config, fmt.Errorf("invalid MIN_CONCURRENCY value: %w", err)
	}

	// Get minimum requests (default: 1000)
	minRequestsStr := os.Getenv("MIN_REQUESTS")
	if minRequestsStr == "" {
		minRequestsStr = "1000"
	}
	config.MinRequests, err = strconv.Atoi(minRequestsStr)
	if err != nil {
		return config, fmt.Errorf("invalid MIN_REQUESTS value: %w", err)
	}

	// Get http_bench path (default: ./http_bench/http_bench)
	config.HttpBenchPath = os.Getenv("HTTP_BENCH_PATH")
	if config.HttpBenchPath == "" {
		config.HttpBenchPath = "./http_bench/http_bench"
	}

	return config, nil
}

func main() {
	config, err := loadConfig()
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}

	fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
	fmt.Printf("FA (Fetch Agent) - HTTP Benchmark Worker\n")
	fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
	fmt.Printf("API URL:          %s\n", config.AppURL)
	fmt.Printf("Poll interval:    %v\n", config.PollInterval)
	fmt.Printf("Min concurrency:  %d\n", config.MinConcurrency)
	fmt.Printf("Min requests:     %d\n", config.MinRequests)
	fmt.Printf("HTTP Bench path:  %s\n", config.HttpBenchPath)
	fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n\n")

	// Start watching jobs
	watchJobs(config)
}
