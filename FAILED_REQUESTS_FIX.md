# Failed Requests Tracking - Fixed

## Problem
Failed requests were not being counted or reported to the API. When benchmarks had connection errors, timeouts, or DNS failures, the `failed` count was always 0.

## Root Cause
The parser only looked for HTTP status codes in the "Status code distribution" section:
```
Status code distribution:
  [200]	999 responses
```

But http_bench outputs connection/network failures as WARN messages:
```
[2026-02-07][WARN] request #1 failed: http request error: dial tcp: no such host
[2026-02-07][WARN] request #2 failed: connection timeout
```

These WARN messages were not being parsed, so failed requests were invisible.

## Solution
Updated `parseBenchmarkOutput()` to count WARN messages:

```go
// Count failed requests from WARN messages
failedRequestRegex := regexp.MustCompile(`\[WARN\].*request #\d+ failed:`)
failedMatches := failedRequestRegex.FindAllString(output, -1)
failedCount := len(failedMatches)

if failedCount > 0 {
    result.FailedCount += failedCount
    result.TotalRequests += failedCount
    log.Printf("Detected %d failed requests from WARN messages", failedCount)
}
```

## Test Results

### Test Case 1: Mixed Success and Failures
```
Input:
  [200]	995 responses
  [WARN] request #1 failed: ...
  [WARN] request #2 failed: ...
  [WARN] request #3 failed: ...
  [WARN] request #4 failed: ...
  [WARN] request #5 failed: ...

Output:
  Total: 1000, Success: 995, Failed: 5 ✅
```

### Test Case 2: All Failures (No Status Codes)
```
Input:
  [WARN] request #1 failed: dns error
  [WARN] request #2 failed: dns error
  [WARN] request #3 failed: connection refused

Output:
  Total: 3, Success: 0, Failed: 3 ✅
```

### Test Case 3: HTTP Error Status Codes
```
Input:
  [200]	500 responses
  [500]	50 responses
  [WARN] request #1 failed: ...
  [WARN] request #5 failed: ...

Output:
  Total: 552, Success: 500, Failed: 52 ✅
```

## Coverage
Now tracks all failure types:
- ✅ Connection errors (dial tcp, no such host)
- ✅ Timeouts
- ✅ DNS failures
- ✅ HTTP error status codes (4xx, 5xx)
- ✅ TLS/SSL errors
- ✅ Network unreachable

## API Reporting
Failed requests now correctly reported:
```json
{
  "requests": 1000,
  "success": 995,
  "failed": 5,
  "rps": 77.0,
  "latency": 126.0
}
```
