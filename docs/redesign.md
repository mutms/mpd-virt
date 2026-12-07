# Redesign network tests

A test log. Sections 0–11 are the experiments the design came from (their
names — `gw`, `c1`, `mpdtest` — are throwaway); 12–14 are runbooks for the
current code. Results are at the end. Sections 10–12 and their results use
the first layout, `/24` networks with gw at `.254` (`10.162.1.0/24`,
`10.162.2.0/24`); the code now uses `10.160.0.0/16` and `10.161.0.0/16`
with gw at `.254.1` (section 15).

## 0. Setup

```sh
container delete --force gw c1 c2
container network delete mpdtest gwtest
mkdir -p ~/tmp/nettest && cd ~/tmp/nettest
cat > Containerfile <<'EOF'
FROM alpine:3.22
RUN apk add --no-cache iproute2 nftables wireguard-tools wireguard-go dnsmasq avahi curl tcpdump socat bind-tools iputils netcat-openbsd openssh-client
EOF
container build -t nettest .
container network create --internal --subnet 192.168.210.0/24 mpdtest
container network create --subnet 192.168.211.0/24 gwtest
container run -d --name gw --cap-add NET_ADMIN --cap-add NET_RAW --read-only-path NONE --network default,mtu=1500 --network gwtest,mac=02:00:00:00:21:01,mtu=1500 --network mpdtest,mac=02:00:00:00:21:00,mtu=1500 nettest sleep infinity
container run -d --name c1 --cap-add NET_ADMIN --cap-add NET_RAW --read-only-path NONE --network mpdtest,mac=02:00:00:00:10:01,mtu=1500 nettest sleep infinity
container run -d --name c2 --cap-add NET_ADMIN --cap-add NET_RAW --read-only-path NONE --network mpdtest,mac=02:00:00:00:10:02,mtu=1500 nettest sleep infinity
container exec gw sysctl -w net.ipv6.conf.default.disable_ipv6=1 net.ipv6.conf.eth0.disable_ipv6=1 net.ipv6.conf.eth1.disable_ipv6=1 net.ipv6.conf.eth2.disable_ipv6=1
container exec c1 sysctl -w net.ipv6.conf.default.disable_ipv6=1 net.ipv6.conf.eth0.disable_ipv6=1
container exec c2 sysctl -w net.ipv6.conf.default.disable_ipv6=1 net.ipv6.conf.eth0.disable_ipv6=1
container exec gw sh -c 'ip addr add 192.168.210.254/24 dev eth2 && ip addr add 192.168.211.254/24 dev eth1'
container exec gw sh -c 'ip route change 192.168.210.0/24 dev eth2 src 192.168.210.254 && ip route change 192.168.211.0/24 dev eth1 src 192.168.211.254'
container exec gw sh -c 'sysctl -w net.ipv4.ip_forward=1 && nft add table ip nat && nft "add chain ip nat post { type nat hook postrouting priority 100; }" && nft add rule ip nat post oifname eth0 masquerade'
container exec gw sh -c 'umask 077; wg genkey > /tmp/k'
container exec c1 sh -c 'umask 077; wg genkey > /tmp/k'
container exec gw sh -c 'wg pubkey < /tmp/k' | container exec -i c1 sh -c 'cat > /tmp/peer'
container exec c1 sh -c 'wg pubkey < /tmp/k' | container exec -i gw sh -c 'cat > /tmp/peer'
container exec -d gw wireguard-go -f wg0
container exec -d c1 wireguard-go -f wg0
sleep 1
container exec gw sh -c 'wg set wg0 listen-port 51820 private-key /tmp/k peer $(cat /tmp/peer) allowed-ips 10.99.0.2/32 && ip addr add 10.99.0.1/24 dev wg0 && ip link set wg0 mtu 1420 up'
container exec c1 sh -c 'wg set wg0 private-key /tmp/k peer $(cat /tmp/peer) endpoint 192.168.210.254:51820 allowed-ips 0.0.0.0/0 persistent-keepalive 25 && ip addr add 10.99.0.2/24 dev wg0 && ip link set wg0 mtu 1420 up && ip route replace default dev wg0'
container exec -d gw dnsmasq -k --no-resolv --server=192.168.65.1 --listen-address=10.99.0.1 --bind-dynamic --log-queries --log-facility=-
container exec c1 sh -c 'echo nameserver 10.99.0.1 > /etc/resolv.conf'
sleep 2
container exec c1 ping -c2 10.99.0.1
container exec c1 curl -m5 -sI https://1.1.1.1
container exec gw ping -c2 10.99.0.2
container exec c1 wg show
for c in gw c1 c2; do container exec $c ip -6 addr; done
container exec c1 cat /etc/resolv.conf
container exec c1 nslookup speed.cloudflare.com
```

## 1. pf

```sh
sudo pfctl -s info | head -1
sudo pfctl -s Anchors
ifconfig -a | grep -B4 'inet 192.168.210.1 '
sudo pfctl -E
echo 'block drop quick inet from 192.168.210.0/24 to any' | sudo pfctl -a com.apple/mpdtest -f -
sudo pfctl -a com.apple/mpdtest -s rules
container exec c1 ping -c2 192.168.210.1
container exec c1 ping -c2 192.168.210.254
container exec c1 ping -c2 192.168.210.4
container exec c1 curl -m5 -sI https://1.1.1.1
echo 'block drop quick inet from 192.168.210.0/24 to 192.168.210.1' | sudo pfctl -a com.apple/mpdtest -f -
container exec c1 ping -c2 192.168.210.1
container exec c1 ping -c2 192.168.210.254
container exec c1 curl -m5 -sI https://1.1.1.1
sudo pfctl -a com.apple/mpdtest -F rules
```

## 1b. pf and Private Relay

```sh
echo 'pass quick inet from 192.0.2.0/24 to any' | sudo pfctl -a com.apple/mpdtest -f -
sleep 20
sudo pfctl -a com.apple/mpdtest -F rules
sleep 20
echo 'block drop quick inet from 192.168.210.0/24 to any' | sudo pfctl -a com.apple/mpdtest -f -
sleep 20
sudo pfctl -a com.apple/mpdtest -F rules
```

## 1c. Application Firewall: what guests reach on the Mac

```sh
/usr/libexec/ApplicationFirewall/socketfilterfw --getglobalstate --getblockall --getallowsigned --getstealthmode
container exec c1 nc -z -w1 192.168.210.1 1-10000
container exec c1 nc -z -w1 192.168.210.1 49152-65535
sudo lsof -nP -iTCP -sTCP:LISTEN | grep -v 127.0.0.1 | grep -v '\[::1\]'
```

## 2. Throughput and fragmentation

Terminal A:

```sh
container exec gw tcpdump -ni any -c 20 icmp
```

Terminal B:

```sh
container exec gw curl -s -o /dev/null -w '%{speed_download}\n' 'https://speed.cloudflare.com/__down?bytes=50000000'
container exec c1 curl -s -o /dev/null -w '%{speed_download}\n' 'https://speed.cloudflare.com/__down?bytes=50000000'
```

## 3. exec -i binary

```sh
dd if=/dev/urandom of=/tmp/rnd bs=1m count=50
shasum /tmp/rnd
container exec -i c1 sha1sum < /tmp/rnd
```

## 4. mDNS names from the Mac

```sh
container exec c1 hostname
container exec c1 ip link show eth0
container exec c1 ip link set eth0 multicast on
container exec c1 ip link show eth0
container exec -d c1 sh -c 'sed -i "s/^#*enable-dbus=.*/enable-dbus=no/" /etc/avahi/avahi-daemon.conf && avahi-daemon --no-drop-root --no-chroot --debug > /tmp/avahi.log 2>&1'
sleep 5
container exec c1 ps
container exec c1 cat /tmp/avahi.log
dscacheutil -q host -a name c1.local
ping -c2 c1.local
```

## 5. Project subnet behind c1

```sh
container exec gw sh -c 'wg set wg0 peer $(cat /tmp/peer) allowed-ips 10.99.0.2/32,10.163.200.0/24 && ip route add 10.163.200.0/24 dev wg0'
container exec c1 ip addr add 10.163.200.10/32 dev lo
container exec -d c1 socat TCP-LISTEN:8080,bind=10.163.200.10,fork,reuseaddr SYSTEM:'echo HTTP/1.0 200 OK; echo; echo c1-project'
sleep 1
container exec gw curl -m5 -s http://10.163.200.10:8080/
sudo route -n add -net 10.163.200.0/24 192.168.211.254
curl -m5 -s http://10.163.200.10:8080/
```

## 6. Isolation between guests

```sh
container exec c2 ip route add 10.163.200.0/24 via 192.168.210.3
container exec c2 curl -m5 -s http://10.163.200.10:8080/
container exec c1 sh -c 'nft add table inet f && nft "add chain inet f in { type filter hook input priority 0; }" && nft add rule inet f in iifname eth0 ip daddr 10.163.200.0/24 drop'
container exec c2 curl -m5 -s http://10.163.200.10:8080/
container exec c2 ip route replace 10.163.200.0/24 via 192.168.210.254
container exec c2 curl -m5 -s http://10.163.200.10:8080/
container exec gw sh -c 'nft add table inet f && nft "add chain inet f fwd { type filter hook forward priority 0; }" && nft add rule inet f fwd iifname eth2 oifname wg0 drop'
container exec c2 curl -m5 -s http://10.163.200.10:8080/
curl -m5 -s http://10.163.200.10:8080/
container exec c1 curl -m5 -sI https://1.1.1.1
sudo route -n delete -net 10.163.200.0/24
```

## 7. Address stability

```sh
container exec gw ip -br addr
container stop gw && container start gw && container exec gw ip -br addr
container system stop && container system start
container start gw
container start c1
container start c2
container exec gw ip -br addr
container exec c1 ip -br addr
container network inspect mpdtest gwtest
```

## 8. Read-only share into gw

```sh
mkdir -p ~/tmp/gwshare
echo hello > ~/tmp/gwshare/state.json
container run -d --name gwro --cap-add ALL --read-only-path NONE --mount type=bind,source=/Users/skodak/tmp/gwshare,target=/etc/gw,readonly nettest sleep infinity
container exec gwro cat /etc/gw/state.json
echo changed > ~/tmp/gwshare/state.json
container exec gwro cat /etc/gw/state.json
sleep 5
container exec gwro cat /etc/gw/state.json
printf 'replaced-by-rename\n' > ~/tmp/gwshare/new.json
mv ~/tmp/gwshare/new.json ~/tmp/gwshare/state.json
container exec gwro cat /etc/gw/state.json
container exec gwro ls -la /etc/gw
container exec gwro mount
container exec gwro sh -c 'echo bad > /etc/gw/state.json'
container exec gwro sh -c 'mount -o remount,rw /etc/gw && echo bad > /etc/gw/state.json'
container exec gwro sh -c 't=$(awk "\$2==\"/etc/gw\"{print \$1}" /proc/mounts); echo tag=$t; umount /etc/gw; mkdir -p /mnt/x && mount -t virtiofs $t /mnt/x && echo bad > /mnt/x/state.json'
cat ~/tmp/gwshare/state.json
container delete --force gwro
```

## 9. Named volume for gw state

```sh
container volume create gwstate
container run -d --name gwv --cap-add ALL --read-only-path NONE --mount type=volume,source=gwstate,target=/var/lib/gw nettest sleep infinity
container exec gwv mount
printf '{"peers":1}\n' | container exec -i gwv sh -c 'cat > /var/lib/gw/state.json.new && mv /var/lib/gw/state.json.new /var/lib/gw/state.json'
container exec gwv cat /var/lib/gw/state.json
container delete --force gwv
container run -d --name gwv --cap-add ALL --read-only-path NONE --mount type=volume,source=gwstate,target=/var/lib/gw nettest sleep infinity
container exec gwv cat /var/lib/gw/state.json
container run -d --name gwv2 --cap-add ALL --read-only-path NONE --mount type=volume,source=gwstate,target=/var/lib/gw nettest sleep infinity
container volume list
container volume inspect gwstate
container delete --force gwv gwv2
container volume delete gwstate
```

## 10. Final layout: mpdgw + mpdnet

```sh
container delete --force gw c1 c2 gwro gwv gwv2
container network delete mpdtest gwtest mpdgw mpdnet
sudo route -n delete -net 10.163.0.0/16
mkdir -p ~/tmp/nettest && cd ~/tmp/nettest
cat > Containerfile <<'EOF'
FROM alpine:3.22
RUN apk add --no-cache iproute2 nftables wireguard-tools wireguard-go dnsmasq avahi curl tcpdump socat bind-tools iputils netcat-openbsd openssh-client
EOF
container build -t nettest .
container network create --subnet 10.162.1.0/24 mpdgw
container network create --internal --subnet 10.162.2.0/24 mpdnet
container run -d --name gw --cap-add NET_ADMIN --cap-add NET_RAW --read-only-path NONE --network mpdgw,mac=02:00:00:00:21:01,mtu=1500 --network mpdnet,mac=02:00:00:00:21:00,mtu=1500 nettest sleep infinity
container run -d --name c1 --cap-add NET_ADMIN --cap-add NET_RAW --read-only-path NONE --network mpdnet,mac=02:00:00:00:10:01,mtu=1500 nettest sleep infinity
container exec gw sysctl -w net.ipv6.conf.all.disable_ipv6=1 net.ipv6.conf.default.disable_ipv6=1
container exec c1 sysctl -w net.ipv6.conf.all.disable_ipv6=1 net.ipv6.conf.default.disable_ipv6=1
container exec gw ip -br addr
container exec gw ip route
container exec gw cat /etc/resolv.conf
container exec gw ping -c2 1.1.1.1
container exec gw nslookup speed.cloudflare.com
container exec c1 ip route
```

Secondary .254 on both networks, interface found by subnet:

```sh
container exec gw sh -c 'i=$(ip -o -4 addr show to 10.162.1.0/24 | head -n1 | cut -d" " -f2); ip addr add 10.162.1.254/24 dev $i && ip route change 10.162.1.0/24 dev $i src 10.162.1.254'
container exec gw sh -c 'i=$(ip -o -4 addr show to 10.162.2.0/24 | head -n1 | cut -d" " -f2); ip addr add 10.162.2.254/24 dev $i && ip route change 10.162.2.0/24 dev $i src 10.162.2.254'
container exec gw ip -br addr
container exec gw ip route
ping -c2 10.162.1.254
ping -c2 10.162.2.254
container exec c1 ping -c2 10.162.2.254
container exec c1 ping -c2 -W2 10.162.1.254
container exec c1 ping -c2 -W2 10.162.2.1
```

NAT, WireGuard over 10.162.2.254, tunnel 10.162.0.0/24:

```sh
container exec gw sh -c 'i=$(ip -o -4 addr show to 10.162.1.0/24 | head -n1 | cut -d" " -f2); sysctl -w net.ipv4.ip_forward=1 && nft add table ip nat && nft "add chain ip nat post { type nat hook postrouting priority 100; }" && nft add rule ip nat post oifname $i masquerade'
container exec gw nft list ruleset
container exec gw sh -c 'umask 077; wg genkey > /tmp/k'
container exec c1 sh -c 'umask 077; wg genkey > /tmp/k'
container exec gw sh -c 'wg pubkey < /tmp/k' | container exec -i c1 sh -c 'cat > /tmp/peer'
container exec c1 sh -c 'wg pubkey < /tmp/k' | container exec -i gw sh -c 'cat > /tmp/peer'
container exec -d gw wireguard-go -f wg0
container exec -d c1 wireguard-go -f wg0
sleep 1
container exec gw sh -c 'wg set wg0 listen-port 51820 private-key /tmp/k peer $(cat /tmp/peer) allowed-ips 10.162.0.101/32,10.163.101.0/24 && ip addr add 10.162.0.1/24 dev wg0 && ip link set wg0 mtu 1420 up && ip route add 10.163.101.0/24 dev wg0'
container exec c1 sh -c 'wg set wg0 private-key /tmp/k peer $(cat /tmp/peer) endpoint 10.162.2.254:51820 allowed-ips 0.0.0.0/0 persistent-keepalive 25 && ip addr add 10.162.0.101/24 dev wg0 && ip link set wg0 mtu 1420 up && ip route replace default dev wg0'
container exec -d gw dnsmasq -k --listen-address=10.162.0.1 --listen-address=10.162.1.254 --bind-dynamic --host-record=probe.101.mpd.test,10.163.101.10 --log-queries --log-facility=-
container exec c1 sh -c 'echo nameserver 10.162.0.1 > /etc/resolv.conf'
sleep 2
container exec c1 wg show
container exec c1 ping -c2 10.162.0.1
container exec gw ping -c2 10.162.0.101
container exec c1 curl -m5 -sI https://1.1.1.1
container exec c1 nslookup speed.cloudflare.com
container exec c1 nslookup probe.101.mpd.test
```

Mac → gw DNS and project subnet:

```sh
dig @10.162.1.254 probe.101.mpd.test +short
dig @10.162.1.254 speed.cloudflare.com +short
container exec c1 ip addr add 10.163.101.10/32 dev lo
container exec -d c1 socat TCP-LISTEN:8080,bind=10.163.101.10,fork,reuseaddr SYSTEM:'echo HTTP/1.0 200 OK; echo; echo c1-project'
sleep 1
container exec gw curl -m5 -s http://10.163.101.10:8080/
netstat -rn -f inet | grep 10.163
sudo route -n add -net 10.163.0.0/16 10.162.1.254
route -n get 10.163.101.10
curl -m5 -s http://10.163.101.10:8080/
sudo route -n delete -net 10.163.0.0/16
```

Restart: interface order and default route after a stop/start of gw:

```sh
container stop gw
container start gw
container exec gw ip -br addr
container exec gw ip route
```

## 11. Real gateway: start, test VM, restart

```sh
cd ~/Developer/mpd-virt && git pull
container delete --force gw c1 c2 mpd-gw mpd-dummy mpd-101
container network delete mpdtest gwtest mpdgw mpdnet
container volume delete mpd-gw-state
sudo route -n delete -net 10.163.0.0/16
gateway/bin/start.sh --rebuild
sleep 3
container logs mpd-gw
container exec mpd-gw ip -br addr
container exec mpd-gw ip route
container exec mpd-gw nft list ruleset
container exec mpd-gw wg show
curl -s -m3 http://10.162.1.254/
dig @10.162.1.254 speed.cloudflare.com +short
```

Test VM:

```sh
container run -d --name mpd-101 --cap-add NET_ADMIN --cap-add NET_RAW --read-only-path NONE --network mpdnet,mac=02:00:00:00:10:01,mtu=1500 nettest sleep infinity
container exec mpd-101 sh -c 'umask 077; wg genkey > /tmp/k; ip link add br0 type bridge; ip addr add 10.163.101.1/24 dev br0; ip addr add 10.163.101.10/32 dev br0; ip link set br0 up'
container exec mpd-gw gw peer add 101 "$(container exec mpd-101 sh -c 'wg pubkey < /tmp/k')"
container exec mpd-gw gw pubkey | container exec -i mpd-101 sh -c 'cat > /tmp/peer'
container exec -d mpd-101 wireguard-go -f wg0
sleep 1
container exec mpd-101 sh -c 'wg set wg0 private-key /tmp/k peer $(cat /tmp/peer) endpoint 10.162.2.254:51820 allowed-ips 0.0.0.0/0 persistent-keepalive 25 && ip addr add 10.162.0.101/24 dev wg0 && ip link set wg0 mtu 1420 up && ip route replace default dev wg0 && echo nameserver 10.162.0.1 > /etc/resolv.conf'
container exec -d mpd-101 dnsmasq -k --listen-address=10.163.101.1 --bind-dynamic --no-resolv --no-hosts --address=/101.mpd.test/10.163.101.10
container exec -d mpd-101 socat TCP-LISTEN:80,bind=10.163.101.10,fork,reuseaddr SYSTEM:'echo HTTP/1.0 200 OK; echo; echo vm101-project'
sleep 3
container exec mpd-gw gw peer list
container exec mpd-gw wg show
container exec mpd-101 curl -m5 -sI https://1.1.1.1
container exec mpd-101 curl -m3 -s http://10.162.1.254/
dig @10.162.1.254 site.101.mpd.test +short
sudo route -n add -net 10.163.0.0/16 10.162.1.254
curl -s -m5 http://10.163.101.10/
```

Restart:

```sh
ifconfig -l
netstat -rn -f inet | grep 10.16
container stop mpd-gw
ifconfig -l
netstat -rn -f inet | grep 10.16
gateway/bin/start.sh
sleep 3
ifconfig -l
netstat -rn -f inet | grep 10.16
route -n get 10.163.101.10
container exec mpd-gw gw peer list
curl -s -m3 http://10.162.1.254/
sleep 25
container exec mpd-gw wg show
container exec mpd-101 curl -m5 -sI https://1.1.1.1
dig @10.162.1.254 site.101.mpd.test +short
curl -s -m5 http://10.163.101.10/
```

## 12. mpd-virt create on top of the old v0.1 state

Old `~/.mpd-virt`, old root CA in the Keychain, old ssh-config blocks all
stay. Expect the first `create` to refuse the old root CA.

```sh
sudo mpd-proxy down
cd ~/Developer/mpd && git pull
cd ~/Developer/mpd-virt && git pull
make install
mpd-virt --version
mpd-virt list
container delete --force gw c1 c2 mpd-gw mpd-dummy mpd-101
container network delete mpdtest gwtest mpdgw mpdnet
container volume delete mpd-gw-state
container image delete mpd-gw mpd-vm
sudo route -n delete -net 10.163.0.0/16
gateway/bin/start.sh --rebuild
container image list
sudo route -n add -net 10.163.0.0/16 10.162.1.254
cat /etc/resolver/mpd.test
container/bin/build.sh
mpd-virt remove 101 --yes
mpd-virt create 101
```

New root CA:

```sh
rm -rf ~/.mpd-virt/conf/caroot
sudo security delete-certificate -c "mpd Root CA" /Library/Keychains/System.keychain
security find-certificate -a -c "mpd Root CA" /Library/Keychains/System.keychain
mpd-virt create 101
sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain ~/.mpd-virt/conf/caroot/rootCA.pem
mpd-virt start 101
curl -sI https://101.mpd.test/
ssh mpd-101 hostname
```

Gateway restart, stop/start, remove:

```sh
container stop mpd-gw
gateway/bin/start.sh
mpd-virt start 101
mpd-virt stop 101
mpd-virt start 101
mpd-virt list
open https://101.mpd.test/
```

Gateway restart without `mpd-virt start` (VM reconnects on its own within ~2 min):

```sh
container stop mpd-gw
gateway/bin/start.sh
sleep 150
curl -sI https://101.mpd.test/
```

Remove (separately, after the browser checks):

```sh
mpd-virt remove 101 --yes
container ls -a
```

## 13. A LAN server name

```sh
mpd-virt gw server add git.mpd.test 10.1.10.101
mpd-virt gw server list
dscacheutil -q host -a name git.mpd.test
ssh mpd-101 getent hosts git.mpd.test
ssh mpd-101 nc -zv -w 3 git.mpd.test 22
```

## 14. Switch a Mac from v0.1

The old VMs (Parallels, UTM, Proxmox) are no longer managed: keep or delete
them in their own app. Clean up `~/.mpd-virt` by hand, including the old
`conf/caroot`: the mini takes the MacBook Air's root, so LAN server
certificates verify in every VM.

```sh
sudo mpd-proxy uninstall
cd ~/Developer/mpd-proxy && make uninstall
cd ~/Developer/mpd && git pull
cd ~/Developer/mpd-virt && git pull
make install
mpd-virt --version
container --version
container system start
sudo security delete-certificate -c "mpd Root CA" /Library/Keychains/System.keychain
security find-certificate -a -c "mpd Root CA" /Library/Keychains/System.keychain
mkdir -p ~/.mpd-virt/conf
scp -r mbair:.mpd-virt/conf/caroot ~/.mpd-virt/conf/
chmod 700 ~/.mpd-virt/conf/caroot
openssl x509 -in ~/.mpd-virt/conf/caroot/rootCA.pem -noout -fingerprint -sha256
sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain ~/.mpd-virt/conf/caroot/rootCA.pem
gateway/bin/start.sh
```

Run the `sudo` route and resolver commands `start.sh` prints, then:

```sh
container/bin/build.sh
mpd-virt create 101
mpd-virt gw server add git.mpd.test 10.1.10.101
mpd-virt gw server add devoci.mpd.test 10.1.10.103
ssh mpd-101 getent hosts git.mpd.test
open https://exttests.101.mpd.test/
```

For the OCI mirror, write `{"oci_mirror_location": "devoci.mpd.test:<port>"}`
to `~/.mpd-virt/config.json`, then `mpd-virt update 101`.

## 15. Renumber to the /16 networks

On a Mac already on nextgen with the `/24` networks (`start.sh` refuses
them). Pull mpd and mpd-virt first.

```sh
cd ~/Developer/mpd-virt && make install
mpd-virt uninstall
sudo route -n delete -net 10.163.0.0/16
gateway/bin/start.sh --rebuild
```

Run the `sudo` route and resolver commands `start.sh` prints, then:

```sh
container network inspect mpdgw mpdnet
curl -s http://10.160.254.1/
container/bin/build.sh
mpd-virt create 101
ssh mpd-101 ip route
ssh mpd-101 sudo wg show
mpd-virt gw server add git.mpd.test 10.1.10.101
mpd-virt gw server add devoci.mpd.test 10.1.10.103
open https://exttests.101.mpd.test/
```

## 16. Container DNS names for the VMs

Replaces section 4: VMs no longer run avahi.

```sh
# ~/.config/container/config.toml:
#   [dns]
#   domain = "mpdvm.test"
sudo container system dns create mpdvm.test
container system stop && container system start
container run -d --rm --name mpd-dnstest --network mpdnet docker.io/library/alpine:latest sleep 3600
container inspect mpd-dnstest | grep -A3 '"dns"'
dig @127.0.0.1 -p 2053 mpd-dnstest.mpdvm.test +short
ping -c1 mpd-dnstest.mpdvm.test
container stop mpd-dnstest
```

## Cleanup

```sh
container delete --force gw c1 c2 mpd-gw mpd-dummy mpd-101
container network delete mpdtest gwtest mpdgw mpdnet
container volume delete mpd-gw-state
sudo route -n delete -net 10.163.0.0/16
```

## Results

| Test | Result |
|---|---|
| IPv6 | Global IPv6 on custom networks appears late via RA (prefix + MAC-derived suffix); link-local immediate and MAC-stable |
| IPv4 allocation | Allocator does not reuse addresses for recreated containers on an existing network; fresh network starts at .2. Use static secondary .254 on gw |
| Baseline | mpdtest has no egress; guests reach each other, gw and the Mac (.1); resolver is 192.168.210.1 |
| Routing via gw | Works: guest default via gw, NAT out eth0, ping + https |
| MTU | frag-needed from gw on >MTU segments from c1 (likely TSO through vmnet); PMTU recovers |
| Secondary address | Static .254/.253 on gw reachable from guests (plain ARP) and from the Mac |
| Mac route | Mac route 10.163.200.0/24 via 192.168.211.254 reaches gw |
| WireGuard | No kernel WireGuard; wireguard-go on /dev/net/tun works. IPv4 endpoint .254 works for egress and ingress once gw's subnet routes use src .254 |
| WireGuard link-local | Fails: gw receives on eth2 but never transmits the reply |
| pf | pf already enabled by com.apple.internet-sharing (vmnet). Anchor com.apple/mpdtest: "block drop quick inet from 192.168.210.0/24 to any" blocks guests→Mac, guest↔guest and WireGuard egress unaffected (bridge103). Private Relay showed "unavailable, incompatible software" while rules were loaded, recovered after flush |
| pf + Private Relay | Any rule in a custom anchor (even a pass rule matching TEST-NET 192.0.2.0/24) makes Private Relay unavailable; it recovers once the anchor is flushed. A permanent pf anchor and Private Relay are mutually exclusive |
| Application Firewall | Enabled, built-in signed allowed, downloaded signed not. Guest c1 reaches Mac TCP only on 53 (mDNSResponder DNS proxy) and 64283 (rapportd); all other Mac listeners are localhost-only. Used instead of pf (Private Relay) |
| DNS | Mac DNS proxy 192.168.210.1:53 times out for guests on the internal network. Guests need gw's resolver (dnsmasq on 10.99.0.1, added to setup) |
| Throughput | gw direct 8.05 / 11.1 MB/s, c1 via WireGuard + NAT + gw DNS 7.78 / 11.5 MB/s (two runs). Tunnel overhead within noise; no ICMP frag-needed seen |
| exec -i | 50 MiB random stdin through container exec -i: hashes match, binary-clean (ssh ProxyCommand viable) |
| mDNS names | Works with no DNS setup: avahi in c1 → Mac resolves c1.local (v4 + global v6) and pings it. Requires `ip link set eth0 multicast on` (runtime leaves MULTICAST off). IPv6 mDNS sends fail (ff02::fb unreachable, default route in wg0); IPv4 is enough |
| Container DNS names | Works on mpdnet: the Mac resolves `<name>.mpdvm.test` to the container's mpdnet address. Needs both `[dns] domain` in `~/.config/container/config.toml` (then `container system stop/start`, which stops every container) and `sudo container system dns create`, which only writes `/etc/resolver/containerization.<domain>`. `--dns-domain` alone registers nothing. The domain is stored in the container at creation (`inspect` → `dns.domain`): a container created earlier has no name until recreated |
| Project subnet | |
| Isolation | |
| Read-only share | `--mount type=bind,...,readonly` is enforced by the Mac: as root with ALL caps, plain write → EROFS, after `remount,rw` → Permission denied, fresh virtiofs mount → Operation not permitted; host file unchanged. Mac-side edits reach the guest but not coherently: in-place overwrite read as truncated "change", correct after 5 s; write-temp + mv read immediately gives ENOENT (stale dentry), correct on the next command. Use the share for slow-changing inputs read at start; push live state via `container exec -i gw gw-apply < state.json` |
| Named volume | ext4 block device (/dev/vdc). State pushed via `exec -i` stdin + mv lands complete; survives container delete + recreate. Second running container on the same volume refused (VZ "storage device attachment is invalid"): exclusive. Default size 512 GiB sparse image under ~/Library/Application Support/com.apple.container/volumes/. Use for gw state instead of the read-only share |
| Layout: gw default route via mpdgw (first network) | Yes: eth0 = mpdgw (first), eth1 = mpdnet; default via 10.162.1.1 dev eth0. c1 on mpdnet gets default via 10.162.2.1 (Mac) |
| Layout: gw egress + DNS without `default` network | Works: ping 1.1.1.1, resolver 10.162.1.1 (Mac DNS proxy serves the NAT network) |
| Layout: .254 on mpdgw (NAT) from Mac | Works: Mac pings 10.162.1.254 |
| Layout: .254 on mpdnet from Mac and c1 | Works: Mac and c1 ping 10.162.2.254 |
| Layout: c1 reaches 10.162.1.254 / 10.162.2.1 | 10.162.1.254: no (c1's default via the Mac does not cross into mpdgw). 10.162.2.1 (Mac): yes, ICMP |
| Layout: WireGuard to 10.162.2.254, egress, DNS | Works: handshake to 10.162.2.254:51820, tunnel ping both ways, c1 https via wg0 + NAT on the mpdgw interface, dnsmasq on 10.162.0.1 resolves external + probe.101.mpd.test. Interface lookup by subnet needs head -n1 once .254 exists. Primary addresses not reused after network recreate (gw .3/.4, c1 .5) |
| Layout: Mac dig @10.162.1.254 | Works: probe.101.mpd.test and external names |
| Layout: Mac route 10.163.0.0/16 → project | Works: route via 10.162.1.254 on bridge101 (no prior 10.163 routes); Mac curl reaches c1's 10.163.101.10:8080 through gw + wg0 |
| Layout: interface order after gw restart | Stable: eth0 = mpdgw, eth1 = mpdnet, default via 10.162.1.1. Primary v4 changed again (.4/.6); .254, sysctls (IPv6 back) and nft lost — entrypoint must reapply |
| Gateway: start.sh build + run on Apple | Works: image tagged docker.io/library/mpd-gw:latest, networks + volume + mpd-gw created, gw serves on 10.162.1.254:80 |
| Gateway: gw-init (.254, one default route, nft, wg, dnsmasq) | Works: eth0 = mpdgw, eth1 = mpdnet, single default via 10.162.1.1, ruleset loaded, wg0 listening 51820, Mac dig @10.162.1.254 resolves. wireguard-go prints its "kernel has WireGuard" banner anyway (cosmetic) |
| Gateway: test VM tunnel, egress, blocked to 10.162.1.254 | Works: `gw peer add` + `gw pubkey`, handshake (gw learns endpoint from the VM), egress https, 10.162.1.254 blocked. Apple kernel has no `dummy` link type; `bridge` works |
| Gateway: Mac dig + curl to 10.163.101.10 | Works: site.101.mpd.test forwarded by gw to the VM's dnsmasq; Mac route → gw → wg0 → VM http |
| Gateway restart: bridge + Mac route survive | Run 1 (no mpd-dummy) — no: bridge101 (mpdgw, gw is its only member) disappears with gw and the 10.163/16 route goes with it; on start the bridge returns under the same name, without the route. Same as podman. bridge102 (mpdnet) stays while the VM is on it |
| Gateway restart: peers, tunnel, DNS recover | Peer re-applied from the volume. 25 s after start: no handshake yet, VM egress failed; gw dig site.101.mpd.test answered right after. Recovery check pending |
| mpd-virt on old v0.1 state | Works after `make install`: old registry dir cleared by create, image names `localhost/mpd-gw` and `localhost/mpd-vm` kept as given (no docker.io expansion) |
| mpd-virt create + start | Works: VM on mpdnet registered with mpd-gw, DNS through the tunnel, new root CA trusted in the Keychain, exttests over https + http, `https://101.mpd.test/` in browsers |
| mpd-virt after gw restart, stop/start | Works: start after gw restart re-registers + restarts the tunnel; stop/start brings the VM back on a new address (registry updated); DNS, https and the browser work after both; Mac route survives gw restart (mpd-dummy) |
| gw restart without mpd-virt start | Works: VM reconnects on its own; https 200 within 150 s |
| mDNS from the real image | Works after two fixes: Apple names the link `enp0s1` (not eth0); avahi drop-in sets MULTICAST on en*/eth*; Mac pings mpd-101.local |
| VM link lockdown | Works after mpd firewall matches the link by exclusion (not lo/wg0/bridges): VM → Mac 10.162.2.1:80 times out (curl rc 28). Before, rules keyed on eth0 matched nothing on Apple |
| Static ssh-config (`Host mpd-???`, `HostName %h.local`) | Works: `ssh mpd-101` reaches mpd-101.local with the key pinned in ~/.mpd-virt/known_hosts/mpd-101; old per-VM blocks dropped |
| Backend cleanup (single `vm` package, slim vm.json, no `--username`/`--full`) | Works: create, stop, start, remove on the Mac |
| uninstall | Works: deletes the VM, then mpd-gw, mpd-dummy, mpd-gw-state and both networks; keeps the root CA and the developer's own files. Reinstall after it (start.sh, create, start) passes with no re-trust |
| LAN server name (`mpd-virt gw server add`, `remove`, `list`) | Works: the Mac and the VM resolve it through gw at once; VM reaches 10.1.10.101:22 |
| `/dev/shm` size | Runtime mounts 64M (Apple and podman). fstab `tmpfs /dev/shm … size=50%` in the image, applied by systemd-remount-fs: 5.9G on a 12g VM |
| Linux dev browsers (`dev/podman-configure.sh`) | Works: Firefox (policy) and Chromium (NSS) trust the root CA; `https://exttests.101.mpd.test/` loads in both |
| Stability | Global IPv6 fd00:a1:21x::ff:fe00:21xx (MAC-derived) does appear on custom networks, just late (RA). gw stop/start: primary v4 changes (.2→.5/.3), .254 secondaries, wg0 and all exec-applied config lost; link-local stable. gw config must be applied by gw's own entrypoint on every start. `container start` takes one id. After `container system stop/start`: networks persist, allocator resets (gw .2/.2, c1 .3 — depends on start order). Global v6 on custom networks identical across stop/start and system restart (fixed prefix + fixed MAC), only delayed. eth0 on default has a random MAC per start |
