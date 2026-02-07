# FA (Fetch Agent) - HTTP Benchmark Worker

A lightweight Go-based worker agent that polls a job queue API and executes HTTP benchmarks using the bundled http_bench tool.

## Features

- 🔄 Continuous job polling from a central API
- 🚀 Automated HTTP benchmark execution
- 📊 Result parsing and reporting
- ⚙️ Configurable concurrency and request limits
- 🔧 Environment-based configuration

## Architecture

```
API Server (Job Queue)
       ↓
    FA Worker (this project)
       ↓
  http_bench execution
       ↓
  Report results back to API
```

## Prerequisites

- Go 1.23.1 or higher
- http_bench (included in `./http_bench/` directory)
- API server providing job endpoints

## Installation

```bash
# Clone the repository
cd /path/to/fa

# Build http_bench first
cd http_bench
go build -o http_bench .
cd ..

# Install fa dependencies
go mod download

# Build the fa application
go build -o fa .
```

## Configuration

Create a `.env` file based on `.env.example`:

```bash
cp .env.example .env
```

### Environment Variables

| Variable | Description | Default | Required |
|----------|-------------|---------|----------|
| `APP_URL` | Base URL of the job API server | - | Yes |
| `POLL_INTERVAL` | Job polling interval in seconds | `10` | No |
| `MIN_CONCURRENCY` | Minimum concurrent connections for benchmarks | `10` | No |
| `MIN_REQUESTS` | Minimum number of requests per benchmark | `1000` | No |
| `HTTP_BENCH_PATH` | Path to http_bench binary | `./http_bench/http_bench` | No |

### Example Configuration

```env
APP_URL=http://localhost:8080
POLL_INTERVAL=10
MIN_CONCURRENCY=10
MIN_REQUESTS=1000
HTTP_BENCH_PATH=./http_bench/http_bench
```

## Usage

```bash
# Run the worker
./fa

# Or with go run
go run main.go
```

## API Endpoints

The worker expects the following API endpoints:

### GET /jobs

Returns available jobs to process.

**Response:**
```json
[
  {
    "id": 1,
    "url": "http://example.com/api/test",
    "time": 30,
    "status": true,
    "created_at": "2025-02-07T12:00:00Z",
    "stats": {
      "id": 1,
      "job_id": 1,
      "requests": 0,
      "failed": 0,
      "success": 0
    }
  }
]
```

Returns empty array `[]` when no jobs are available.

### POST /jobs/{id}/stats

Reports benchmark results back to the API.

**Request Body:**
```json
{
  "requests": 1000,
  "success": 980,
  "failed": 20,
  "rps": 325.5,
  "latency": 15.3
}
```

## How It Works

1. **Polling Loop**: Worker polls `/jobs` endpoint every `POLL_INTERVAL` seconds
2. **Job Detection**: When a new job is received (different job ID), processing begins
3. **Benchmark Execution**: Runs `http_bench` with configured parameters:
   - Concurrency: `MIN_CONCURRENCY`
   - Requests: `MIN_REQUESTS`
   - Duration: `job.Time` (if specified)
   - Target: `job.URL`
4. **Result Parsing**: Extracts metrics from http_bench output
5. **Result Reporting**: POSTs results back to `/jobs/{id}/stats`
6. **Continuous Processing**: Continues polling until API returns empty array

## Benchmark Execution

The worker executes http_bench with the following command structure:

```bash
http_bench -c {MIN_CONCURRENCY} -n {MIN_REQUESTS} -d {job.Time}s -m GET {job.URL}
```

## Parsed Metrics

The worker extracts and reports the following metrics:

- **Total Requests**: Total number of requests executed
- **Success Count**: Number of successful requests
- **Failed Count**: Number of failed requests
- **RPS**: Requests per second
- **Average Latency**: Average response time in milliseconds

## Example Output

```
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
FA (Fetch Agent) - HTTP Benchmark Worker
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
API URL:          http://localhost:8080
Poll interval:    10s
Min concurrency:  10
Min requests:     1000
HTTP Bench path:  ./http_bench/http_bench
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

Starting to watch http://localhost:8080/jobs every 10s
New job received:
Job ID: 1, URL: http://example.com/api/test, Status: true, Time: 30 sec
Job ID 1 - Starting benchmark for URL: http://example.com/api/test
Executing: ./http_bench/http_bench -c 10 -n 1000 -d 30s -m GET http://example.com/api/test
Job ID 1 - Benchmark completed
Benchmark Results - Total: 1000, Success: 980, Failed: 20, RPS: 325.50, Avg Latency: 15.30 ms
Job 1 results reported successfully
```

## Development

### Project Structure

```
fa/
├── http_bench/       # HTTP benchmark tool (bundled)
├── main.go           # Main application logic
├── go.mod            # Go module definition
├── go.sum            # Go dependencies lock
├── .env.example      # Example environment configuration
├── .env              # Your local configuration (gitignored)
├── .gitignore        # Git ignore rules
├── fa                # Compiled binary
└── README.md         # This file
```

### Building

```bash
# Build for current platform
go build -o fa .

# Build for Linux
GOOS=linux GOARCH=amd64 go build -o fa-linux .

# Build for macOS
GOOS=darwin GOARCH=amd64 go build -o fa-darwin .
```

## Bundled Tools

- **http_bench** (`./http_bench/`) - HTTP/HTTPS/HTTP2/HTTP3/WebSocket benchmark tool
  - See [http_bench/README.md](./http_bench/README.md) for detailed documentation

## License

MIT License
