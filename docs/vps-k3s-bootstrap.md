# Billmesh VPS and K3s bootstrap

This runbook prepares one single-server ARM64 K3s cluster for Billmesh
development and a separate single-server ARM64 K3s cluster for production.
Complete it before configuring Kubernetes Access or deploying workloads from
the main [deployment runbook](deployment.md).

The procedure assumes Debian or Ubuntu with systemd. It is intentionally
conservative because K3s installs containerd, Flannel networking, iptables
rules, and Kubernetes system services. Review every change against other
software already running on the VPS.

Development and production must not share a VPS, K3s datastore, kubeconfig,
Cloudflare tunnel credential, or backup. A Billmesh VPS may host other services
only after their port, capacity, route, container-network, and recovery
requirements have been reviewed explicitly.

## 1. Approved topology

| Setting | Development | Production |
| --- | --- | --- |
| VPS | Development ARM64 VPS | Production ARM64 VPS |
| K3s node name | billmesh-development-server | billmesh-production-server |
| Kubernetes namespace | billmesh-development | billmesh-production |
| Kubernetes Access hostname | k8s-tociva-dev.tociva.com | k8s-tociva-prod.tociva.com |
| Pod CIDR | 10.42.0.0/16 | 10.42.0.0/16 |
| Service CIDR | 10.43.0.0/16 | 10.43.0.0/16 |
| Datastore | Single-node embedded etcd | Single-node embedded etcd |

The identical pod and Service CIDRs are safe because the clusters are
independent. If both clusters are ever joined to the same private routed
network, review the CIDRs before installation.

This design is not highly available. A single VPS failure takes down that
environment. Use three server nodes or an approved external datastore when
control-plane high availability is required.

## 2. Safety gates

Before modifying either VPS:

- confirm a current provider snapshot or other recoverable VPS backup exists;
- confirm an independent administrator session remains open;
- confirm the Cloudflare SSH path works before changing a firewall or SSH;
- record existing services, listening ports, routes, and container networks;
- confirm 10.42.0.0/16 and 10.43.0.0/16 do not overlap existing networks;
- confirm ports 6443 and 10250 are unused;
- confirm at least 2 CPU cores, 4 GiB RAM, and adequate SSD-backed disk;
- schedule production changes in an approved maintenance window.

Never expose TCP 6443 publicly. The local Cloudflare connector reaches
127.0.0.1:6443 and administrators or CI connect through Cloudflare Access.

## 3. Inspect both VPS hosts

### 3.1 Development preflight

Run on the development VPS:

~~~sh
hostnamectl
uname -m
cat /etc/os-release
nproc
free -h
df -h /
swapon --show

sudo ss -lntup
ip route show
ip route show | grep -E '10\.(42|43)\.' || echo "Default K3s pod and Service CIDRs appear unused"

command -v docker >/dev/null 2>&1 && sudo docker ps
command -v docker >/dev/null 2>&1 && sudo docker network ls
sudo systemctl --failed --no-pager
sudo ufw status verbose
~~~

### 3.2 Production preflight

Run the same checks independently on the production VPS:

~~~sh
hostnamectl
uname -m
cat /etc/os-release
nproc
free -h
df -h /
swapon --show

sudo ss -lntup
ip route show
ip route show | grep -E '10\.(42|43)\.' || echo "Default K3s pod and Service CIDRs appear unused"

command -v docker >/dev/null 2>&1 && sudo docker ps
command -v docker >/dev/null 2>&1 && sudo docker network ls
sudo systemctl --failed --no-pager
sudo ufw status verbose
~~~

Stop if either default K3s CIDR overlaps an existing route or container
network. Select non-overlapping pod and Service CIDRs before proceeding and use
the same selected values consistently in that cluster and its firewall rules.

## 4. Prepare both operating systems

Do not perform an unattended distribution upgrade. Review pending package and
kernel updates, preserve a second administrator session, and reboot only during
the approved window.

### 4.1 Development host packages and kernel settings

Run on the development VPS:

~~~sh
sudo apt-get update
sudo apt-get install -y ca-certificates curl jq openssl ufw
apt list --upgradable

sudo modprobe overlay
sudo modprobe br_netfilter
sudoedit /etc/modules-load.d/k3s.conf
~~~

Place this content in /etc/modules-load.d/k3s.conf:

~~~text
overlay
br_netfilter
~~~

Create the kubelet and networking sysctl file:

~~~sh
sudoedit /etc/sysctl.d/90-kubelet.conf
~~~

Place this content in /etc/sysctl.d/90-kubelet.conf:

~~~text
vm.panic_on_oom=0
vm.overcommit_memory=1
kernel.panic=10
kernel.panic_on_oops=1
net.ipv4.ip_forward=1
net.bridge.bridge-nf-call-iptables=1
net.bridge.bridge-nf-call-ip6tables=1
~~~

Apply and verify:

~~~sh
sudo sysctl --system
sudo sysctl vm.panic_on_oom vm.overcommit_memory
sudo sysctl kernel.panic kernel.panic_on_oops
sudo sysctl net.ipv4.ip_forward
~~~

### 4.2 Production host packages and kernel settings

Run the equivalent commands independently on the production VPS:

~~~sh
sudo apt-get update
sudo apt-get install -y ca-certificates curl jq openssl ufw
apt list --upgradable

sudo modprobe overlay
sudo modprobe br_netfilter
sudoedit /etc/modules-load.d/k3s.conf
sudoedit /etc/sysctl.d/90-kubelet.conf
~~~

Use the exact modules and sysctl content shown in Section 4.1, then verify:

~~~sh
sudo sysctl --system
sudo sysctl vm.panic_on_oom vm.overcommit_memory
sudo sysctl kernel.panic kernel.panic_on_oops
sudo sysctl net.ipv4.ip_forward
~~~

If swapon --show produced output on either VPS, disable swap for the current
boot and remove or comment only the matching swap entry in /etc/fstab using
sudoedit. Do not make an unreviewed broad edit to /etc/fstab.

Development:

~~~sh
sudo swapoff -a
sudoedit /etc/fstab
swapon --show
~~~

Production:

~~~sh
sudo swapoff -a
sudoedit /etc/fstab
swapon --show
~~~

## 5. Review firewall policy

K3s and Flannel manage networking rules. If UFW remains enabled, trust traffic
from the selected pod and Service CIDRs. Do not add a public allow rule for
6443. Preserve the currently verified SSH management path before enabling or
changing UFW.

Review and apply the development rules:

~~~sh
sudo ufw status numbered
sudo ufw allow from 10.42.0.0/16 to any comment 'K3s development pods'
sudo ufw allow from 10.43.0.0/16 to any comment 'K3s development services'
sudo ufw deny in to any port 6443 proto tcp comment 'Block public K3s API'
sudo ufw status numbered
~~~

Review and apply the production rules separately:

~~~sh
sudo ufw status numbered
sudo ufw allow from 10.42.0.0/16 to any comment 'K3s production pods'
sudo ufw allow from 10.43.0.0/16 to any comment 'K3s production services'
sudo ufw deny in to any port 6443 proto tcp comment 'Block public K3s API'
sudo ufw status numbered
~~~

If UFW is currently inactive, do not enable it remotely until an explicit SSH
allow rule has been verified from a second session. Also configure the VPS
provider firewall to deny public 6443. Future multi-node clusters require
additional private-node rules; do not open VXLAN or kubelet ports to the
Internet.

## 6. Create the K3s configuration

The configuration uses embedded etcd so scheduled snapshots are available and
the cluster can later be expanded to three server nodes. It disables Traefik
and ServiceLB because Billmesh uses ClusterIP Services and Cloudflare routing.

### 6.1 Development K3s configuration

Run on the development VPS:

~~~sh
sudo install -d -m 0755 /etc/rancher/k3s
sudoedit /etc/rancher/k3s/config.yaml
~~~

Use:

~~~yaml
node-name: billmesh-development-server
cluster-init: true
write-kubeconfig-mode: "0600"
protect-kernel-defaults: true
secrets-encryption: true
disable:
  - traefik
  - servicelb
node-label:
  - "billmesh.cloud/environment=development"
etcd-snapshot-compress: true
etcd-snapshot-schedule-cron: "0 */6 * * *"
etcd-snapshot-retention: 28
~~~

Protect and review the file:

~~~sh
sudo chown root:root /etc/rancher/k3s/config.yaml
sudo chmod 600 /etc/rancher/k3s/config.yaml
sudo sed -n '1,160p' /etc/rancher/k3s/config.yaml
~~~

### 6.2 Production K3s configuration

Run independently on the production VPS:

~~~sh
sudo install -d -m 0755 /etc/rancher/k3s
sudoedit /etc/rancher/k3s/config.yaml
~~~

Use:

~~~yaml
node-name: billmesh-production-server
cluster-init: true
write-kubeconfig-mode: "0600"
protect-kernel-defaults: true
secrets-encryption: true
disable:
  - traefik
  - servicelb
node-label:
  - "billmesh.cloud/environment=production"
etcd-snapshot-compress: true
etcd-snapshot-schedule-cron: "0 */6 * * *"
etcd-snapshot-retention: 28
~~~

Protect and review the production file:

~~~sh
sudo chown root:root /etc/rancher/k3s/config.yaml
sudo chmod 600 /etc/rancher/k3s/config.yaml
sudo sed -n '1,160p' /etc/rancher/k3s/config.yaml
~~~

Do not put cluster tokens, Cloudflare credentials, database credentials, or
application secrets in this file.

## 7. Install the pinned K3s release

Billmesh currently pins Kubernetes client tooling to the 1.36 minor line.
Install K3s v1.36.7+k3s1 on both hosts. Review and approve a version change
before rerunning the installer.

The official installer persists K3s as a systemd service and reads
/etc/rancher/k3s/config.yaml.

### 7.1 Install development

Run on the development VPS:

~~~sh
curl --fail --silent --show-error --location https://get.k3s.io --output /tmp/install-k3s.sh
chmod 700 /tmp/install-k3s.sh
less /tmp/install-k3s.sh
sudo env INSTALL_K3S_VERSION='v1.36.7+k3s1' sh /tmp/install-k3s.sh
rm -f /tmp/install-k3s.sh
~~~

### 7.2 Install production

Only after development installation and verification succeed, run on the
production VPS:

~~~sh
curl --fail --silent --show-error --location https://get.k3s.io --output /tmp/install-k3s.sh
chmod 700 /tmp/install-k3s.sh
less /tmp/install-k3s.sh
sudo env INSTALL_K3S_VERSION='v1.36.7+k3s1' sh /tmp/install-k3s.sh
rm -f /tmp/install-k3s.sh
~~~

Do not use the installer's uninstall script on a configured environment; it is
destructive.

## 8. Verify both clusters

### 8.1 Verify development

Run on the development VPS:

~~~sh
sudo systemctl status k3s --no-pager
sudo journalctl -u k3s -n 100 --no-pager
sudo k3s --version
sudo k3s kubectl get nodes -o wide
sudo k3s kubectl get pods --all-namespaces
sudo ss -lntp | grep ':6443'
curl --insecure --max-time 10 https://127.0.0.1:6443/version
sudo k3s secrets-encrypt status
~~~

The node must become Ready, system pods must become Running or Completed, and
the API must answer locally before continuing.

Create and list a first development snapshot:

~~~sh
sudo k3s etcd-snapshot save --name pre-billmesh-development
sudo k3s etcd-snapshot list
sudo test -f /var/lib/rancher/k3s/server/token
~~~

### 8.2 Verify production

Run separately on the production VPS:

~~~sh
sudo systemctl status k3s --no-pager
sudo journalctl -u k3s -n 100 --no-pager
sudo k3s --version
sudo k3s kubectl get nodes -o wide
sudo k3s kubectl get pods --all-namespaces
sudo ss -lntp | grep ':6443'
curl --insecure --max-time 10 https://127.0.0.1:6443/version
sudo k3s secrets-encrypt status
~~~

Create and list a first production snapshot:

~~~sh
sudo k3s etcd-snapshot save --name pre-billmesh-production
sudo k3s etcd-snapshot list
sudo test -f /var/lib/rancher/k3s/server/token
~~~

Back up snapshots and /var/lib/rancher/k3s/server/token to an approved
encrypted off-host location. A local snapshot on the same VPS is not disaster
recovery. Never print or commit the server token.

## 9. Verify the Cloudflare connector

The connector may already host other routes. Do not replace its token or remove
unrelated applications.

Development VPS:

~~~sh
sudo systemctl status cloudflared --no-pager
sudo journalctl -u cloudflared -n 100 --no-pager
curl --insecure --max-time 10 https://127.0.0.1:6443/version
~~~

Production VPS:

~~~sh
sudo systemctl status cloudflared --no-pager
sudo journalctl -u cloudflared -n 100 --no-pager
curl --insecure --max-time 10 https://127.0.0.1:6443/version
~~~

If cloudflared is not installed, create or select the environment's tunnel in
Cloudflare and use its generated connector installation command on only the
matching VPS. Treat the tunnel token as a secret. The systemd service should be
enabled and connected before adding the published application.

Configure these independent published applications:

| Environment | Published hostname | Origin |
| --- | --- | --- |
| Development | k8s-tociva-dev.tociva.com | tcp://localhost:6443 |
| Production | k8s-tociva-prod.tociva.com | tcp://localhost:6443 |

Creation of Access applications, administrator policies, and independent CI
service tokens is covered in
[Stage 7 of the deployment runbook](deployment.md#7-configure-protected-kubernetes-access-and-ci-service-tokens).
Those credentials are created in Cloudflare, not on either VPS.

## 10. Export administrator kubeconfigs

The administrator kubeconfig is a high-privilege credential. Copy it over the
approved SSH path to the operator workstation, store it with mode 0600, and do
not upload it to GitHub.

### 10.1 Development administrator kubeconfig

Run on the operator workstation:

~~~sh
umask 077
development_admin=replace-with-development-admin-user
development_vps=replace-with-development-vps-hostname
ssh "$development_admin@$development_vps" 'sudo cat /etc/rancher/k3s/k3s.yaml' >"$HOME/.kube/billmesh-development-admin.yaml"
chmod 600 "$HOME/.kube/billmesh-development-admin.yaml"
kubectl config set-cluster default --server=https://127.0.0.1:6443 --kubeconfig="$HOME/.kube/billmesh-development-admin.yaml"
~~~

With the development Cloudflare Access proxy running locally:

~~~sh
KUBECONFIG="$HOME/.kube/billmesh-development-admin.yaml" kubectl get nodes -o wide
~~~

### 10.2 Production administrator kubeconfig

Run separately on the operator workstation:

~~~sh
umask 077
production_admin=replace-with-production-admin-user
production_vps=replace-with-production-vps-hostname
ssh "$production_admin@$production_vps" 'sudo cat /etc/rancher/k3s/k3s.yaml' >"$HOME/.kube/billmesh-production-admin.yaml"
chmod 600 "$HOME/.kube/billmesh-production-admin.yaml"
kubectl config set-cluster default --server=https://127.0.0.1:6443 --kubeconfig="$HOME/.kube/billmesh-production-admin.yaml"
~~~

With the production Cloudflare Access proxy running locally:

~~~sh
KUBECONFIG="$HOME/.kube/billmesh-production-admin.yaml" kubectl get nodes -o wide
~~~

Stop one local proxy before starting the other because both bind
127.0.0.1:6443.

## 11. Backup and recovery requirements

Before the first workload deployment:

- verify scheduled snapshots are created every six hours;
- retain 28 compressed local snapshots;
- copy snapshots and the matching server token to encrypted off-host storage;
- document the backup owner, retention, and restoration authority;
- perform a development restore exercise before approving production;
- take an on-demand snapshot before every K3s upgrade.

List snapshots independently:

Development VPS:

~~~sh
sudo k3s etcd-snapshot list
~~~

Production VPS:

~~~sh
sudo k3s etcd-snapshot list
~~~

Restoration is destructive and environment-specific. Follow the official
[K3s backup and restore procedure](https://docs.k3s.io/datastore/backup-restore)
during an approved maintenance window; never restore a development snapshot or
server token into production.

## 12. Upgrade procedure

Upgrade development first and allow an agreed soak period before production.
Do not follow an unpinned release channel.

Development upgrade preparation:

~~~sh
sudo k3s etcd-snapshot save --name pre-upgrade-development
sudo k3s etcd-snapshot list
sudo systemctl status k3s --no-pager
~~~

Production upgrade preparation:

~~~sh
sudo k3s etcd-snapshot save --name pre-upgrade-production
sudo k3s etcd-snapshot list
sudo systemctl status k3s --no-pager
~~~

After reviewing release notes and approving an exact version, download and
review the official installer again, then rerun it with
INSTALL_K3S_VERSION set to that exact version. Preserve every option in
/etc/rancher/k3s/config.yaml. Re-run the full verification section after each
upgrade.

## 13. Completion checklist

Development is ready only when:

- the development node is Ready;
- system pods are healthy;
- 127.0.0.1:6443 answers locally;
- public 6443 is blocked;
- secret encryption reports enabled;
- a development etcd snapshot and server-token backup exist;
- the development Cloudflare connector and Access proxy work;
- the development administrator kubeconfig works through the local proxy.

Production is ready only when the equivalent production checks pass
independently and the development installation has already been validated.

Then return to
[Stage 3 of the deployment runbook](deployment.md#3-resolve-the-github-repository-identity).
If Stages 3 through 6 are already complete, resume at Stage 7 for Cloudflare
Access, cluster RBAC, restricted CI kubeconfigs, and GitHub environment upload.

## References

- [K3s quick start](https://docs.k3s.io/quick-start)
- [K3s configuration file](https://docs.k3s.io/installation/configuration)
- [K3s requirements](https://docs.k3s.io/installation/requirements)
- [K3s CIS hardening guide](https://docs.k3s.io/security/hardening-guide)
- [K3s embedded etcd](https://docs.k3s.io/installation/ha-embedded)
- [K3s etcd snapshots](https://docs.k3s.io/cli/etcd-snapshot)
- [K3s v1.36.7 release](https://github.com/k3s-io/k3s/releases/tag/v1.36.7%2Bk3s1)
