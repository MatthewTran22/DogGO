export type Lang = 'curl' | 'python' | 'node' | 'go' | 'java'

export type TokenClass =
  | 'kw'
  | 'str'
  | 'fn'
  | 'type'
  | 'flag'
  | 'prop'
  | 'key'

export type Token = [text: string, cls?: TokenClass]

type ScriptLang = Exclude<Lang, 'curl'>

const KEYWORDS: Record<ScriptLang, ReadonlySet<string>> = {
  python: new Set(['import', 'while', 'True', 'try', 'except', 'as', 'def', 'for', 'in', 'if', 'not', 'return', 'pass']),
  node: new Set([
    'const',
    'async',
    'function',
    'try',
    'await',
    'if',
    'throw',
    'new',
    'catch',
    'finally',
    'for',
    'let',
    'return',
  ]),
  go: new Set([
    'package',
    'import',
    'const',
    'func',
    'if',
    'nil',
    'return',
    'defer',
    'for',
    'var',
    'map',
    'true',
  ]),
  java: new Set([
    'import',
    'public',
    'class',
    'private',
    'static',
    'final',
    'long',
    'void',
    'try',
    'catch',
    'for',
    'int',
    'if',
    'return',
    'new',
    'throws',
  ]),
}

const TOKEN_PATTERN =
  /(YOUR_API_KEY|"(?:\\.|[^"\\])*"|`(?:\\.|[^`\\])*`|\b[A-Za-z_][A-Za-z0-9_]*\b)/g

function pushString(tokens: Token[], text: string) {
  const keyIndex = text.indexOf('YOUR_API_KEY')
  if (keyIndex === -1) {
    tokens.push([text, 'str'])
    return
  }

  tokens.push([text.slice(0, keyIndex), 'str'])
  tokens.push(['YOUR_API_KEY', 'key'])
  tokens.push([text.slice(keyIndex + 'YOUR_API_KEY'.length), 'str'])
}

function sample(source: string, language: ScriptLang): Token[] {
  const tokens: Token[] = []
  let cursor = 0

  for (const match of source.matchAll(TOKEN_PATTERN)) {
    const index = match.index
    const text = match[0]

    if (index > cursor) tokens.push([source.slice(cursor, index)])

    if (text.startsWith('"') || text.startsWith('`')) {
      pushString(tokens, text)
    } else if (text === 'YOUR_API_KEY') {
      tokens.push([text, 'key'])
    } else if (KEYWORDS[language].has(text)) {
      tokens.push([text, 'kw'])
    } else if (/^[A-Z]/.test(text)) {
      tokens.push([text, 'type'])
    } else if (/^\s*\(/.test(source.slice(index + text.length))) {
      tokens.push([text, 'fn'])
    } else if (/^\s*:/.test(source.slice(index + text.length))) {
      tokens.push([text, 'prop'])
    } else {
      tokens.push([text])
    }

    cursor = index + text.length
  }

  if (cursor < source.length) tokens.push([source.slice(cursor)])
  return tokens
}

export const SAMPLES: Record<Lang, Token[]> = {
  curl: [
    ['curl', 'fn'],
    [' '],
    ['-fsS --retry 3 --retry-max-time 30 --max-time 10', 'flag'],
    [' \\\n  '],
    ['-X', 'flag'],
    [' POST '],
    ['https://doggo.ink/api/heartbeat', 'str'],
    [' \\\n  '],
    ['-H', 'flag'],
    [' '],
    ['"Authorization: Bearer ', 'str'],
    ['YOUR_API_KEY', 'key'],
    ['"', 'str'],
  ],
  python: sample(
    `import random
import time
import requests

URL = "https://doggo.ink/api/heartbeat"
HEADERS = {"Authorization": "Bearer YOUR_API_KEY"}
INTERVAL_SECONDS = 60
RETRYABLE = {408, 429, 500, 502, 503, 504}

def send_heartbeat():
    for attempt in range(4):  # 1 request + 3 retries
        wait = 2 ** attempt  # 1, 2, 4 seconds
        try:
            response = requests.post(URL, headers=HEADERS, timeout=10)
            if response.status_code not in RETRYABLE:
                response.raise_for_status()
                return
            wait = max(wait, int(response.headers.get("Retry-After", 0)))
        except (requests.ConnectionError, requests.Timeout):
            pass
        except requests.HTTPError as error:
            print(f"Heartbeat rejected: {error}")
            return
        if attempt < 3:
            time.sleep(wait + random.random() / 2)
    print("Heartbeat failed after 4 attempts")

while True:
    send_heartbeat()
    time.sleep(INTERVAL_SECONDS)`,
    'python',
  ),
  node: sample(
    `const URL = "https://doggo.ink/api/heartbeat";
const INTERVAL_SECONDS = 60;
const RETRYABLE = new Set([408, 429, 500, 502, 503, 504]);
const sleep = (seconds) => new Promise((done) => setTimeout(done, seconds * 1000));

async function sendHeartbeat() {
  for (let attempt = 0; attempt < 4; attempt++) {
    let wait = 2 ** attempt; // 1, 2, 4 seconds
    try {
      const response = await fetch(URL, {
        method: "POST",
        headers: { Authorization: "Bearer YOUR_API_KEY" },
        signal: AbortSignal.timeout(10_000),
      });
      if (!RETRYABLE.has(response.status)) {
        if (!response.ok) console.error(\`Heartbeat rejected: HTTP \${response.status}\`);
        return;
      }
      wait = Math.max(wait, Number(response.headers.get("Retry-After")) || 0);
    } catch {
      // Network error or timeout: retry.
    }
    if (attempt < 3) await sleep(wait + Math.random() / 2);
  }
  console.error("Heartbeat failed after 4 attempts");
}

async function run() {
  await sendHeartbeat();
  setTimeout(run, INTERVAL_SECONDS * 1000);
}

run();`,
    'node',
  ),
  go: sample(
    `package main

import (
    "log"
    "math/rand"
    "net/http"
    "strconv"
    "time"
)

const (
    url      = "https://doggo.ink/api/heartbeat"
    interval = 60 * time.Second
)

var client = &http.Client{Timeout: 10 * time.Second}

var retryable = map[int]bool{408: true, 429: true, 500: true, 502: true, 503: true, 504: true}

func sendHeartbeat() {
    for attempt := 0; attempt < 4; attempt++ {
        wait := time.Duration(1<<attempt) * time.Second // 1, 2, 4 seconds
        req, err := http.NewRequest("POST", url, nil)
        if err != nil {
            log.Println("Heartbeat failed:", err)
            return
        }
        req.Header.Set("Authorization", "Bearer YOUR_API_KEY")

        resp, err := client.Do(req)
        if err == nil {
            resp.Body.Close()
            if !retryable[resp.StatusCode] {
                if resp.StatusCode >= 400 {
                    log.Println("Heartbeat rejected:", resp.Status)
                }
                return
            }
            if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && time.Duration(s)*time.Second > wait {
                wait = time.Duration(s) * time.Second
            }
        }
        if attempt < 3 {
            time.Sleep(wait + time.Duration(rand.Intn(500))*time.Millisecond)
        }
    }
    log.Println("Heartbeat failed after 4 attempts")
}

func main() {
    for {
        sendHeartbeat()
        time.Sleep(interval)
    }
}`,
    'go',
  ),
  java: sample(
    `import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.Set;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

public class Heartbeat {
    private static final long INTERVAL_SECONDS = 60;
    private static final Set<Integer> RETRYABLE = Set.of(408, 429, 500, 502, 503, 504);
    private static final HttpClient CLIENT = HttpClient.newHttpClient();

    private static void sendHeartbeat() throws InterruptedException {
        HttpRequest request = HttpRequest.newBuilder()
            .uri(URI.create("https://doggo.ink/api/heartbeat"))
            .header("Authorization", "Bearer YOUR_API_KEY")
            .timeout(Duration.ofSeconds(10))
            .POST(HttpRequest.BodyPublishers.noBody())
            .build();
        for (int attempt = 0; attempt < 4; attempt++) {
            long wait = 1L << attempt; // 1, 2, 4 seconds
            try {
                HttpResponse<Void> response = CLIENT.send(request, HttpResponse.BodyHandlers.discarding());
                if (!RETRYABLE.contains(response.statusCode())) {
                    if (response.statusCode() >= 400) {
                        System.err.println("Heartbeat rejected: HTTP " + response.statusCode());
                    }
                    return;
                }
                long retryAfter = response.headers().firstValueAsLong("Retry-After").orElse(0);
                wait = Math.max(wait, retryAfter);
            } catch (java.io.IOException error) {
                // Network error or timeout: retry.
            }
            if (attempt < 3) {
                Thread.sleep(wait * 1000 + (long) (Math.random() * 500));
            }
        }
        System.err.println("Heartbeat failed after 4 attempts");
    }

    public static void main(String[] args) {
        Executors.newSingleThreadScheduledExecutor().scheduleWithFixedDelay(() -> {
            try {
                sendHeartbeat();
            } catch (InterruptedException error) {
                Thread.currentThread().interrupt();
            }
        }, 0, INTERVAL_SECONDS, TimeUnit.SECONDS);
    }
}`,
    'java',
  ),
}

export const CURL_CRON_SAMPLE =
  '# Run every minute\n' +
  'HEARTBEAT_URL=https://doggo.ink/api/heartbeat\n' +
  'DOGGO_API_KEY=YOUR_API_KEY\n' +
  '* * * * * curl -fsS --retry 3 --retry-max-time 30 --max-time 10 -X POST "$HEARTBEAT_URL" -H "Authorization: Bearer $DOGGO_API_KEY"'

export const CURL_CRON_TOKENS: Token[] = [
  ['# Run every minute\n', 'kw'],
  ['HEARTBEAT_URL='],
  ['https://doggo.ink/api/heartbeat', 'str'],
  ['\nDOGGO_API_KEY='],
  ['YOUR_API_KEY', 'key'],
  ['\n* * * * * '],
  ['curl', 'fn'],
  [' '],
  ['-fsS --retry 3 --retry-max-time 30 --max-time 10 -X', 'flag'],
  [' POST '],
  ['"$HEARTBEAT_URL"', 'str'],
  [' '],
  ['-H', 'flag'],
  [' '],
  ['"Authorization: Bearer $DOGGO_API_KEY"', 'str'],
]
