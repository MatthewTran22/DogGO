# VM CD Config Guide

Step-by-step guide to setup your VM to work with the CI/CD pipeline.

## Requirements

- **Instance**: AMD Micro (1GB RAM) - the flex instance with 24GB RAM was too hard to get. If you somehow got it, nice, but the pipeline might break. We can deal with that later.
- **OS**: Ubuntu 22.04 (Oracle Linux SSH was cringe)
- **Prereq**: You need to have already created a VM through Oracle. Go do that yourself.

---

## Step 1: SSH into your VM

If you have never done this before, GG.

When you created your VM you should have gotten a private and public key to download.

```bash
ssh -i "path_to_your_key" ubuntu@YOUR_VM_IP
```

---

## Step 2: Open Port 80 in Oracle Cloud

We'll use nginx as a reverse proxy, so open port 80 (not 8080).

1. Go to **Oracle Cloud Console**
2. Navigate to **Networking → Virtual Cloud Networks**
3. Click your VCN → **Security Lists**
4. Add an **Ingress Rule**:

| Field | Value |
|-------|-------|
| Source CIDR | `0.0.0.0/0` |
| Protocol | TCP |
| Destination Port | `80` |

---

## Step 3: Install Docker

Copy and paste these commands one by one:

```bash
sudo apt update && sudo apt install docker.io -y
sudo usermod -aG docker ubuntu
newgrp docker
```

This downloads Docker and adds your user to the docker group so you can run docker commands.

> **Note**: `newgrp` works for the current session. You may need to log out and back in for it to persist.

---

## Step 4: Login to GitHub Container Registry

The CI/CD deploys Docker images to the VM through GitHub's container registry. To auto-pull new images, you need to authenticate.

### Create a GitHub PAT

1. Go to **GitHub → Settings → Developer Settings**
2. Click **Personal Access Tokens → Tokens (classic)**
3. Create a new token with the `read:packages` scope enabled

### Login to GHCR

```bash
echo "PASTE_YOUR_PAT_HERE" | docker login ghcr.io -u YOUR_GITHUB_USERNAME --password-stdin
```

### Verify it worked

```bash
docker pull ghcr.io/sjsu-cmpe-195/group-project-watchemgo:latest
```

---

## Step 5: Create Deploy SSH Key

We create new credentials specifically for the CI/CD pipeline, so it can deploy to all our machines.

### Generate the key pair

```bash
ssh-keygen -t ed25519 -f ./senior_project_key -C "deploy_key"
```

### Add public key to authorized_keys

```bash
cat senior_project_key.pub >> ~/.ssh/authorized_keys
```

### Add secrets to GitHub

1. Get the private key:
   ```bash
   cat senior_project_key
   ```
2. Copy the entire output (including the `-----BEGIN...` and `-----END...` lines)
3. Go to your GitHub repo → **Settings → Secrets and variables → Actions**
4. Create two secrets:

| Secret Name | Value |
|-------------|-------|
| `<YOUR_NAME>_VM_KEY` | The private key contents |
| `<YOUR_NAME>_VM_IP` | Your VM's public IP address |

---

## Done!

Once merged to main, the pipeline will automatically deploy to your VM.

Test it with:
```bash
curl http://YOUR_VM_IP/health
```
