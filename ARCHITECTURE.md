# FA Worker Architecture

## Flow Diagram

```
┌─────────────────────────────────────────────────────────────┐
│                    FA Worker Main Loop                       │
│                    (Poll every 10s)                          │
└────────────────┬────────────────────────────────────────────┘
                 │
                 ▼
        ┌────────────────┐
        │  Fetch Jobs    │
        │  from API      │
        └────────┬───────┘
                 │
         ┌───────┴────────┐
         │                │
    ┌────▼─────┐    ┌────▼────────┐
    │ Jobs []  │    │ Empty []    │
    └────┬─────┘    └────┬────────┘
         │               │
         │               ▼
         │      ┌────────────────┐
         │      │ Stop Running   │
         │      │ Benchmark      │
         │      └────────────────┘
         │
         ▼
┌────────────────────┐
│ New Job Received   │
│ Start http_bench   │
│ in Background      │
└────────┬───────────┘
         │
         ▼
┌─────────────────────────────────────────────────────┐
│          Background Benchmark Process                │
│  ┌──────────────────────────────────────────────┐  │
│  │  http_bench running in separate process      │  │
│  └──────────────────────────────────────────────┘  │
│                                                      │
│  ┌──────────────────────────────────────────────┐  │
│  │  Progress Updates (every 10s)                │  │
│  │  - Estimated requests sent                   │  │
│  │  - POST /jobs/{id}/stats                     │  │
│  └──────────────────────────────────────────────┘  │
│                                                      │
│  ┌──────────────────────────────────────────────┐  │
│  │  On Completion:                              │  │
│  │  - Parse final results                       │  │
│  │  - POST final stats to API                   │  │
│  │  - Stop progress updates                     │  │
│  └──────────────────────────────────────────────┘  │
└─────────────────────────────────────────────────────┘
```

## Key Components

### 1. Main Polling Loop (`watchJobs`)
- Polls API every `POLL_INTERVAL` (default: 10s)
- Maintains `currentJobID` across iterations
- Calls `processJobs` on each tick

### 2. Job Processor (`processJobs`)
- Fetches jobs from API
- Manages active `JobRunner` instance
- Handles three scenarios:
  - **Empty array**: Stop running benchmark
  - **Same job ID**: Continue (benchmark running)
  - **New job ID**: Stop old job, start new one

### 3. Background Job Runner (`runJobBackground`)
- Starts `http_bench` as background process
- Creates `JobRunner` with:
  - Command process handle
  - Progress update ticker (10s)
  - Result channel
  - Cancellation channel

### 4. JobRunner Goroutines

**Completion Monitor:**
- Waits for `http_bench` to complete
- Stops progress ticker
- Parses final output
- Sends final results to API
- Signals cancellation

**Progress Reporter:**
- Sends estimated stats every 10s
- Stops when cancelled or completed

## Lifecycle Example

```
T=0s   : Poll API → Job ID 6 received
T=0s   : Start http_bench in background
T=10s  : Progress update #1 → ~1000 requests (estimated)
T=10s  : Poll API → Job ID 6 still active (continue)
T=13s  : http_bench completes
T=13s  : Final results → 999 requests, 999 success
T=13s  : Stop progress updates
T=20s  : Poll API → Empty array received
T=20s  : Worker ready for next job
```

## Stats Reporting

### Progress Updates (every 10s while running)
```json
{
  "requests": <estimated>,
  "success": 0,
  "failed": 0,
  "rps": 0,
  "latency": 0
}
```

### Final Results (on completion)
```json
{
  "requests": 999,
  "success": 999,
  "failed": 0,
  "rps": 77.0,
  "latency": 126.0
}
```

## Improvements Over Original Design

### Before (Synchronous)
- Job runs to completion (blocks polling)
- Single stats report at end
- No way to stop mid-execution
- Long jobs block new job detection

### After (Asynchronous)
- ✅ Job runs in background
- ✅ Periodic progress updates every 10s
- ✅ Can stop on empty job response
- ✅ Continues polling while benchmark runs
- ✅ Proper cleanup and resource management

## Error Handling

- **Benchmark fails to start**: Logged, no JobRunner created
- **API unreachable**: Logged, returns to polling
- **Stats POST fails**: Logged, continues operation
- **Process killed**: Cleanup via JobRunner.Stop()
