# Single-Node Load Test

## 1. Setup

The test used k6 against a single-node server limited to 1 CPU core and 2 GB of memory, run as a Docker Compose stack:

| Service | CPU | Memory |
|---|---|---|
| Postgres | 0.5 core | 1 GB |
| API | 0.5 core | 1 GB |

nginx ran in front of the API with 2,048 connection slots per worker.

**k6 script (`loadtest/k6/breakpoint.js`)**

- Sends `POST /api/heartbeat` through nginx, using 2,000 pre-allocated virtual users (VUs). A VU is a lightweight worker that sends one heartbeat request at a time.
- Ramps the request rate up from 10 req/s, increasing it by 25% every minute.
- Gives each request a 10 s client timeout.
- Aborts on the first failure. A request counts as a failure if it returns a non-200 status, returns 200 without `"status":"active"` in the body, or has a transport error (such as `EOF` or a timeout). It also aborts if k6 cannot meet the offered rate (dropped iterations).

## 2. Requests per second supported

A rate counts as stable when a full minute has no request slower than 500 ms. The highest rate that met this was **94 req/s**: during that minute, none of the 5,632 requests took longer than 500 ms, and there were no errors (measured at nginx).

## 3. Bottleneck

The bottleneck was nginx's connection slots. nginx counts every connection it holds against its 2,048-slot limit, on both sides of a request:

```
k6 --[slot 1]--> nginx --[slot 2]--> API
```

- **Slot 1:** the connection from k6 into nginx. Each VU opens its own connection on its first request and keeps it open afterwards, so idle VUs keep holding a slot.
- **Slot 2:** the connection from nginx out to the API, held only while a request is in progress.

Near the highest request rate, about 1,900 VUs were each holding a connection into nginx:

- About 979 VUs were busy. Their requests were still in progress, and had been taking several seconds to complete (up to about 6 s). Each held two slots: one into nginx and one to the API.
- About 920 VUs were idle. They had finished their requests and still held one slot each.

That is about 2,880 slots wanted against a limit of 2,048. To make room, nginx closed idle connections. These were connections that k6 still treated as open. When a request was next sent on one of them, there was nothing to answer it, and k6 received an `EOF`, which it counts as a transport error. Because the script aborts on the first failure, this ended the run.

The packet captures support this order. nginx sent the connection resets first (08:21:02.751 to .754). The Docker Desktop proxy then closed the matching connections toward k6 about 10 ms later. The first failed request returned in 12 ms, so it was not a timeout.

## 4. Metrics and latency

First transport error only (the other 10 `EOF` errors from the same instant are excluded from the success rate).

**Latency (`http_req_duration`)**

| Average | Median | p(95) | p(99) |
|---|---|---|---|
| 285 ms | 3.3 ms | 2.2 s | 4.4 s |

**Check success rate**

| Check | Passed | Failed | Success rate |
|---|---|---|---|
| `status is 200` | 39,986 | 1 | 99.9975% |
| `monitor is active` | 39,987 | 0 | 100% |

## 5. Conclusion

The run ended when nginx ran out of connection slots, not because of the request rate itself. With 2,000 VUs, about 1,900 VUs held connections open, which left nginx little room. When requests began taking seconds to complete, about 979 busy VUs each needed a second slot to reach the API. nginx closed idle connections to make room, and the first request sent on a closed connection returned `EOF`, which aborted the test at an offered rate of about 167 req/s.
