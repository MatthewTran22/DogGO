# Let's Encrypt SSL Setup

This guide covers obtaining and maintaining Let's Encrypt SSL certificates for a Dockerized application with an nginx reverse proxy. Replace the example values below with your own values. Do not commit real domains, IP addresses, email addresses, credentials, or private-key contents to this repository.

## Prerequisites

### 1. DNS Configuration

The domain must have an A record pointing to the VM's public IP:

```
example.com → YOUR_VM_IP
```

Verify with:

```bash
dig +short example.com
# Should return: YOUR_VM_IP
```

### 2. Firewall and Security List Configuration

Ports 80 (HTTP) and 443 (HTTPS) must be open at **both** layers:

**Cloud-provider network security rules:**

1. Open your cloud provider's network security settings for the VM.
2. Add ingress rules for:
   - Source CIDR: `0.0.0.0/0`, Protocol: TCP, Destination Port: **80**
   - Source CIDR: `0.0.0.0/0`, Protocol: TCP, Destination Port: **443**

**VM-level firewall (iptables/firewalld):**

```bash
# Linux (firewalld)
sudo firewall-cmd --permanent --add-service=http
sudo firewall-cmd --permanent --add-service=https
sudo firewall-cmd --reload

# Ubuntu (ufw)
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw status
```

On a Linux VM with iptables (no firewalld):

```bash
sudo iptables -I INPUT -p tcp --dport 80 -j ACCEPT
sudo iptables -I INPUT -p tcp --dport 443 -j ACCEPT
sudo netfilter-persistent save
```

**Verify ports are reachable** from another machine:

```bash
nc -zv YOUR_VM_IP 80
nc -zv YOUR_VM_IP 443
```

### 3. Nothing Else Listening on Port 80

Certbot standalone mode needs port 80 free. Before running certbot, make sure no container or process is binding to it:

```bash
sudo ss -tlnp | grep ':80'
```

If your nginx container is running and binding to port 80, stop it temporarily (covered below).

## Step 1: Install Certbot

```bash
# Install snapd (usually pre-installed on Ubuntu; on other distributions, install it first)
# Example for a compatible RPM-based distribution:
sudo dnf install -y epel-release
sudo dnf install -y snapd
sudo systemctl enable --now snapd.socket
sudo ln -s /var/lib/snapd/snap /snap
# Log out and back in, or run: sudo snap wait system seed.loaded

# Ubuntu (snapd may be pre-installed):
sudo snap install core
sudo snap refresh core

# Remove any OS-packaged certbot to avoid conflicts
sudo apt remove certbot 2>/dev/null || sudo dnf remove certbot 2>/dev/null || true

# Install certbot via snap
sudo snap install --classic certbot

# Create symlink so certbot is on PATH
sudo ln -sf /snap/bin/certbot /usr/bin/certbot

# Verify
certbot --version
```

## Step 2: Obtain the Certificate

### Option A: Standalone Mode (Recommended for First-Time Setup)

Standalone mode has certbot spin up its own temporary web server on port 80. This is the simplest approach.

**Stop any containers using port 80 first:**

```bash
cd /path/to/your/docker-compose
docker compose down
```

**Run certbot:**

```bash
sudo certbot certonly \
  --standalone \
  --preferred-challenges http \
  -d example.com \
  --non-interactive \
  --agree-tos \
  --email admin@example.com
```

Replace `admin@example.com` with an address you control. Keep the real address out of documentation and source control.

**Expected output on success:**

```
Successfully received certificate.
Certificate is saved at: /etc/letsencrypt/live/example.com/fullchain.pem
Key is saved at:         /etc/letsencrypt/live/example.com/privkey.pem
```

**Restart your containers:**

```bash
docker compose up -d
```

### Option B: Webroot Mode (If You Cannot Stop Nginx)

If you need to keep the containers running, add an ACME challenge location to `nginx.conf`:

```nginx
server {
    listen 80;
    server_name example.com;

    location /.well-known/acme-challenge/ {
        root /var/www/certbot;
    }

    location / {
        return 301 https://$host$request_uri;
    }
}
```

Add a volume to `docker-compose.yml` for the nginx service:

```yaml
volumes:
  - ./certbot/www:/var/www/certbot:ro
```

Then run:

```bash
mkdir -p ./certbot/www

sudo certbot certonly \
  --webroot \
  --webroot-path ./certbot/www \
  -d example.com \
  --non-interactive \
  --agree-tos \
  --email admin@example.com
```

**Option A (standalone) is recommended** when the deployment workflow can stop and restart containers.

## Step 3: Mount Certificates into the Nginx Container

The certificates are stored on the host at `/etc/letsencrypt/`. The nginx container needs read access.

Update the nginx service in `docker-compose.yml`:

```yaml
services:
  nginx:
    # ... existing config ...
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - /etc/letsencrypt:/etc/letsencrypt:ro
```

**Why mount the entire `/etc/letsencrypt` directory:** The files under `/etc/letsencrypt/live/example.com/` are **symlinks** that point to versioned files in `/etc/letsencrypt/archive/example.com/`. Mounting only the `live` directory would break the symlinks inside the container.

Your existing nginx config already expects the certs at the right paths:

```nginx
ssl_certificate     /etc/letsencrypt/live/example.com/fullchain.pem;
ssl_certificate_key /etc/letsencrypt/live/example.com/privkey.pem;
```

Restart the containers:

```bash
docker compose up -d
```

## Step 4: Verify It Works

```bash
# Test HTTPS connectivity
curl -vI https://example.com 2>&1 | grep -E 'subject:|issuer:|expire'

# Detailed cert info
echo | openssl s_client -servername example.com -connect example.com:443 2>/dev/null | openssl x509 -noout -dates -subject -issuer

# Test the health endpoint
curl https://example.com/health
# Should return 200 OK
```

Or open `https://example.com` in a browser and click the padlock icon.

## Step 5: Auto-Renewal Setup

Let's Encrypt certs expire every 90 days. Certbot via snap automatically creates a renewal timer. Verify:

```bash
sudo systemctl list-timers | grep certbot
```

### Configure Renewal Hooks

If using standalone mode, certbot needs port 80 during renewal. Create hooks to stop/start containers:

```bash
# Pre-hook: stop containers to free port 80
sudo mkdir -p /etc/letsencrypt/renewal-hooks/pre
sudo tee /etc/letsencrypt/renewal-hooks/pre/stop-containers.sh << 'SCRIPT'
#!/bin/bash
cd /path/to/your/docker-compose
docker compose down
SCRIPT
sudo chmod +x /etc/letsencrypt/renewal-hooks/pre/stop-containers.sh

# Post-hook: restart containers with fresh certs
sudo mkdir -p /etc/letsencrypt/renewal-hooks/post
sudo tee /etc/letsencrypt/renewal-hooks/post/start-containers.sh << 'SCRIPT'
#!/bin/bash
cd /path/to/your/docker-compose
docker compose up -d
SCRIPT
sudo chmod +x /etc/letsencrypt/renewal-hooks/post/start-containers.sh
```

Replace `/path/to/your/docker-compose` with the actual path on the VM.

### Test Renewal (Dry Run)

```bash
sudo certbot renew --dry-run
```

## Troubleshooting

| Problem | Fix |
|---------|-----|
| "Problem binding to port 80" | Something else is using port 80. Run `sudo ss -tlnp \| grep ':80'` and stop it. |
| "DNS problem: NXDOMAIN" | DNS A record doesn't point to this VM. Check with `dig +short example.com`. |
| "Connection refused" on port 80 | Cloud-provider network rules or the VM firewall may be blocking traffic. Re-check Prerequisites. |
| Nginx won't start after cert setup | Make sure you mounted `/etc/letsencrypt` (not just `live/`) so symlinks resolve. |
| Hit rate limits | Use `--staging` flag for testing: `sudo certbot certonly --standalone -d example.com --staging` |

## Quick Reference

| Task | Command |
|------|---------|
| Get certificate (first time) | `sudo certbot certonly --standalone -d example.com` |
| Check certificate expiry | `sudo certbot certificates` |
| Test renewal | `sudo certbot renew --dry-run` |
| Force renewal | `sudo certbot renew --force-renewal` |
| Check auto-renewal timer | `sudo systemctl list-timers \| grep certbot` |

## Summary of Paths

| What | Path on Host | Path in Container |
|------|-------------|-------------------|
| Certificate + chain | `/etc/letsencrypt/live/example.com/fullchain.pem` | Same (via volume mount) |
| Private key | `/etc/letsencrypt/live/example.com/privkey.pem` | Same (via volume mount) |
| Archive (symlink targets) | `/etc/letsencrypt/archive/example.com/` | Same (via volume mount) |
| Renewal config | `/etc/letsencrypt/renewal/example.com.conf` | N/A (host only) |
| Pre-renewal hook | `/etc/letsencrypt/renewal-hooks/pre/stop-containers.sh` | N/A |
| Post-renewal hook | `/etc/letsencrypt/renewal-hooks/post/start-containers.sh` | N/A |
