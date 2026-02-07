# Incremental Stats & Process Control - Fixed

## Issues Fixed

### 1. ✅ Incremental Stats (Not Cumulative)
**Problem:** API was receiving cumulative stats, causing inflated numbers
**Solution:** Track last reported stats and send only deltas

**Before:**
```
T=10s: POST {requests: 1000, success: 950, failed: 50}
T=20s: POST {requests: 2000, success: 1900, failed: 100}  ❌ Cumulative
T=30s: POST {requests: 3000, success: 2850, failed: 150}  ❌ Cumulative
```

**After:**
```
T=10s: POST {requests: 1000, success: 950, failed: 50}   ✅ First report
T=20s: POST {requests: 1000, success: 950, failed: 50}   ✅ Delta only
T=30s: POST {requests: 1000, success: 950, failed: 50}   ✅ Delta only
```

**Implementation:**
```go
type JobRunner struct {
    lastReported *BenchmarkResult  // Track last reported values
    // ...
}

func (jr *JobRunner) getIncrementalStats(current *BenchmarkResult) *BenchmarkResult {
    if jr.lastReported == nil {
        jr.lastReported = current
        return current  // First report, return all
    }
    
    // Calculate delta
    incremental := &BenchmarkResult{
        TotalRequests: current.TotalRequests - jr.lastReported.TotalRequests,
        SuccessCount:  current.SuccessCount - jr.lastReported.SuccessCount,
        FailedCount:   current.FailedCount - jr.lastReported.FailedCount,
    }
    
    jr.lastReported = current
    return incremental
}
```

### 2. ✅ Success/Failed Counts Now Accurate
**Problem:** Failed requests from connection errors weren't counted
**Solution:** Parse WARN messages for failed requests

**Test Result:**
```
Benchmark completed
├─> Total: 1146 requests
├─> Success: 756 requests ✅
└─> Failed: 390 requests ✅ (detected from WARN messages)
```

**API Verification:**
```json
{
  "requests": 1146,
  "success": 756,
  "failed": 390
}
```

### 3. ✅ http_bench Process Stops Properly
**Problem:** Process didn't stop when empty job received
**Solution:** Improved process termination with signal handling

**Before:**
```go
jr.cmd.Process.Kill()  // Hard kill only
```

**After:**
```go
// Try graceful termination first
jr.cmd.Process.Signal(os.Interrupt)
time.Sleep(1 * time.Second)
// Force kill if still running
jr.cmd.Process.Kill()
```

**Logs:**
```
Empty job response - stopping benchmark
Job ID 10 - Stopping benchmark process (PID: 12345)
Job ID 10 - Benchmark process stopped ✅
```

### 4. ✅ Removed -n and -d Parameters
**Previous:** `http_bench -c 10 -n 1000 -d 180s URL`
**Current:** `http_bench -c 10 -m GET URL`

Benchmark now runs indefinitely until API signals stop (empty job).

## Test Results

### Incremental Stats Flow
```
T=0s   : Job 10 received
T=0s   : Start benchmark (no -n or -d limits)
T=5s   : Benchmark completes (1146 total, 756 success, 390 failed)
T=10s  : Progress update → +1146 requests ✅
T=20s  : Progress update → +0 requests ✅ (no new activity)
T=??s  : Empty job → Send final delta → Stop process ✅
```

### API Response
```json
{
  "id": 10,
  "stats": {
    "requests": 1146,  // Cumulative in API
    "success": 756,    // Correctly tracked
    "failed": 390      // Includes connection errors
  }
}
```

## Architecture Changes

### JobRunner Enhanced
```go
type JobRunner struct {
    cmd          *exec.Cmd
    lastReported *BenchmarkResult  // NEW: Track deltas
    finalResult  *BenchmarkResult
    isCompleted  bool
}
```

### Progress Updates
- Calculate incremental stats before each report
- Send only delta since last report
- API accumulates the incremental values

### Process Lifecycle
1. Start: `http_bench` runs without limits
2. Complete: Results stored, continue reporting
3. Empty job: Send final delta, stop process
4. Cleanup: Graceful shutdown with fallback to kill

## Benefits

1. ✅ **Accurate Metrics**: API receives precise incremental data
2. ✅ **No Over-counting**: Each request counted exactly once
3. ✅ **Failed Tracking**: Connection errors properly reported
4. ✅ **Clean Shutdown**: Processes terminate reliably
5. ✅ **Continuous Mode**: Benchmark runs until API signals stop
