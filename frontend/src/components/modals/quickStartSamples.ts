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
  python: new Set(['import', 'while', 'True', 'try', 'except', 'as']),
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
    ['-X', 'flag'],
    [' POST '],
    ['https://doggo.ink/api/heartbeat', 'str'],
    [' \\\n+  '],
    ['-H', 'flag'],
    [' '],
    ['"Authorization: Bearer ', 'str'],
    ['YOUR_API_KEY', 'key'],
    ['"', 'str'],
  ],
  python: sample(
    `import time
import requests

INTERVAL_SECONDS = 60

while True:
    try:
        response = requests.post(
            "https://doggo.ink/api/heartbeat",
            headers={"Authorization": "Bearer YOUR_API_KEY"},
            timeout=10,
        )
        response.raise_for_status()
    except requests.RequestException as error:
        print(f"Heartbeat failed: {error}")
    time.sleep(INTERVAL_SECONDS)`,
    'python',
  ),
  node: sample(
    `const INTERVAL_SECONDS = 60;

async function sendHeartbeat() {
  try {
    const response = await fetch("https://doggo.ink/api/heartbeat", {
      method: "POST",
      headers: { Authorization: "Bearer YOUR_API_KEY" },
    });
    if (!response.ok) throw new Error(\`HTTP \${response.status}\`);
  } catch (error) {
    console.error("Heartbeat failed:", error);
  } finally {
    setTimeout(sendHeartbeat, INTERVAL_SECONDS * 1000);
  }
}

sendHeartbeat();`,
    'node',
  ),
  go: sample(
    `package main

import (
    "log"
    "net/http"
    "time"
)

const interval = 60 * time.Second

func sendHeartbeat() {
    req, err := http.NewRequest(
        "POST",
        "https://doggo.ink/api/heartbeat",
        nil,
    )
    if err != nil {
        log.Println("Heartbeat failed:", err)
        return
    }
    req.Header.Set("Authorization", "Bearer YOUR_API_KEY")

    resp, err := http.DefaultClient.Do(req)
    if err != nil {
        log.Println("Heartbeat failed:", err)
        return
    }
    defer resp.Body.Close()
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
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

public class Heartbeat {
    private static final long INTERVAL_SECONDS = 60;
    private static final HttpClient CLIENT = HttpClient.newHttpClient();

    private static void sendHeartbeat() {
        try {
            HttpRequest request = HttpRequest.newBuilder()
                .uri(URI.create("https://doggo.ink/api/heartbeat"))
                .header("Authorization", "Bearer YOUR_API_KEY")
                .POST(HttpRequest.BodyPublishers.noBody())
                .build();
            CLIENT.send(request, HttpResponse.BodyHandlers.discarding());
        } catch (Exception error) {
            System.err.println("Heartbeat failed: " + error.getMessage());
        }
    }

    public static void main(String[] args) {
        Executors.newSingleThreadScheduledExecutor().scheduleWithFixedDelay(
            Heartbeat::sendHeartbeat,
            0,
            INTERVAL_SECONDS,
            TimeUnit.SECONDS
        );
    }
}`,
    'java',
  ),
}

export const CURL_CRON_SAMPLE =
  '# Run every minute\n' +
  'HEARTBEAT_URL=https://doggo.ink/api/heartbeat\n' +
  'WATCH_EM_GO_API_KEY=YOUR_API_KEY\n' +
  '* * * * * curl -sX POST "$HEARTBEAT_URL" -H "Authorization: Bearer $WATCH_EM_GO_API_KEY"'

export const CURL_CRON_TOKENS: Token[] = [
  ['# Run every minute\n', 'kw'],
  ['HEARTBEAT_URL='],
  ['https://doggo.ink/api/heartbeat', 'str'],
  ['\nWATCH_EM_GO_API_KEY='],
  ['YOUR_API_KEY', 'key'],
  ['\n* * * * * '],
  ['curl', 'fn'],
  [' '],
  ['-sX', 'flag'],
  [' POST '],
  ['"$HEARTBEAT_URL"', 'str'],
  [' '],
  ['-H', 'flag'],
  [' '],
  ['"Authorization: Bearer $WATCH_EM_GO_API_KEY"', 'str'],
]
