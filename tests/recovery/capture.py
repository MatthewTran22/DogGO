"""Local SMTP sink. No upstream delivery; HTTP exposes captured test messages."""
import json
import socketserver
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

messages = []
lock = threading.Lock()

class SMTP(socketserver.StreamRequestHandler):
    def reply(self, data):
        self.wfile.write(data + b'\r\n')
        self.wfile.flush()

    def handle(self):
        self.reply(b'220 localhost test SMTP')
        while line := self.rfile.readline():
            command = line.split(b' ', 1)[0].strip().upper()
            if command in (b'EHLO', b'HELO'):
                self.reply(b'250-localhost\r\n250 AUTH PLAIN')
            elif command == b'AUTH':
                self.reply(b'235 authenticated')
            elif command == b'DATA':
                self.reply(b'354 send data')
                chunks = []
                while (line := self.rfile.readline()) not in (b'.\r\n', b''):
                    chunks.append(line)
                with lock:
                    messages.append(b''.join(chunks).decode())
                self.reply(b'250 stored')
            elif command == b'QUIT':
                self.reply(b'221 bye')
                return
            else:
                self.reply(b'250 OK')

class HTTP(BaseHTTPRequestHandler):
    def do_GET(self):
        with lock:
            body = json.dumps(messages).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.end_headers()
        self.wfile.write(body)

smtp = socketserver.ThreadingTCPServer(('0.0.0.0', 1025), SMTP)
threading.Thread(target=smtp.serve_forever, daemon=True).start()
ThreadingHTTPServer(('0.0.0.0', 8025), HTTP).serve_forever()
