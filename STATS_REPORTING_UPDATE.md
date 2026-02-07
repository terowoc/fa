# Stats Reporting - Only Real Data

## Problem
Progress updates were sending inaccurate stats:
```json
{
  "requests": 100000,  // Estimated
  "success": 0,        // ❌ Wrong - unknown while running
  "failed": 0          // ❌ Wrong - unknown while running
}
```

This caused the API to receive misleading data.

## Solution
**Only send stats when we have real data from http_bench completion**

### Before
```
T=0s   : Start benchmark
T=10s  : Send {requests: 100k, success: 0, failed: 0} ❌
T=20s  : Send {requests: 200k, success: 0, failed: 0} ❌
T=180s : Complete → Send real stats ✅
```

### After
```
T=0s   : Start benchmark
T=10s  : Log "waiting for completion" (no API call) ✅
T=20s  : Log "waiting for completion" (no API call) ✅
T=180s : Complete → Send {requests: 15234, success: 14890, failed: 344} ✅
T=190s : Send incremental: {+230, +225, +5} ✅
```

## Implementation Changes

### 1. JobRunner Enhanced
```go
type JobRunner struct {
    finalResult  *BenchmarkResult
    currentStats *BenchmarkResult
    isCompleted  bool
    statsLock    sync.Mutex  // Protect concurrent access
}
```

### 2. Progress Updates Logic
```go
// Only send if benchmark completed
if runner.isCompleted && runner.finalResult != nil {
    incrementalStats := runner.getIncrementalStats(currentStats)
    reportJobResult(config.AppURL, job.ID, incrementalStats)
} else {
    // Log only, don't send incomplete data
    log.Printf("Benchmark running: %0.f seconds elapsed", elapsed)
}
```

### 3. Completion Handler
```go
// Parse http_bench output when complete
result := parseBenchmarkOutput(output)

runner.statsLock.Lock()
runner.finalResult = result
runner.currentStats = result
runner.isCompleted = true
runner.statsLock.Unlock()
```

## http_bench Output Parsing

http_bench **does** return total/success/failed:

```
Status code distribution:
  [200]	14890 responses  → Success count ✅
  [500]	344 responses    → Failed count ✅

[WARN] request #1 failed: timeout  → Additional failures ✅
```

Our parser extracts:
- **Success**: 2xx status codes
- **Failed**: Non-2xx status codes + WARN messages
- **Total**: Success + Failed
- **RPS**: Requests/sec from summary
- **Latency**: Average latency in ms

## Test Results

### Benchmark Running (Before Completion)
```
2026/02/07 20:43:07 Benchmark running: 10 seconds elapsed (waiting for completion)
2026/02/07 20:43:17 Benchmark running: 20 seconds elapsed (waiting for completion)
2026/02/07 20:43:27 Benchmark running: 30 seconds elapsed (waiting for completion)
```
**No API calls sent** ✅

### Benchmark Completed
```
2026/02/07 20:45:57 Results ready: Total: 15234, Success: 14890, Failed: 344
2026/02/07 20:46:07 Progress update: +15234 requests (+14890 success, +344 failed)
Job 12 results reported successfully ✅
```

**API receives accurate data:**
```json
{
  "requests": 15234,
  "success": 14890,  // ✅ Real count
  "failed": 344      // ✅ Real count including WARN messages
}
```

## Benefits

1. ✅ **No False Data**: API never receives success: 0, failed: 0
2. ✅ **Accurate Counts**: All stats come from actual http_bench output
3. ✅ **Clean Logs**: Clear indication when waiting vs reporting
4. ✅ **Thread-Safe**: Mutex protects concurrent stat access
5. ✅ **Incremental**: Still sends only deltas after completion

## Architecture

```
┌─────────────────────────────────┐
│    http_bench Process           │
│    Running for 180s             │
└────────────┬────────────────────┘
             │
             ▼
    [No stats available yet]
             │
    T=10s, 20s, 30s...
    Log: "waiting for completion"
    (No API calls)
             │
             ▼
┌─────────────────────────────────┐
│    http_bench Completes         │
│    Outputs Final Summary        │
└────────────┬────────────────────┘
             │
             ▼
      Parse Output:
      - Total: 15234
      - Success: 14890 (from [200] responses)
      - Failed: 344 (from [500] + WARN)
             │
             ▼
┌─────────────────────────────────┐
│    Progress Updates Begin       │
│    Send Incremental Stats       │
│    Every 10 seconds             │
└─────────────────────────────────┘
```

## Summary

http_bench **already returns** total, failed, and success counts in its output. We now:
- Wait for completion before sending any stats
- Parse the complete output accurately  
- Send only real, incremental data to the API
- Never send misleading "success: 0" during runs
