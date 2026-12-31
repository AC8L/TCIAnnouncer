#!/usr/bin/env bash
# Tests the Avahi backend against a real avahi-daemon in a Debian container.
# Needs docker and go.
set -euo pipefail
cd "$(dirname "$0")/.."

image=debian:bookworm-slim
container="tcia-avahi-test-$$"
host=tcia-test
tmp=$(mktemp -d)
failed=0

cleanup() {
	docker rm -f "$container" >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

in_container() { docker exec "$container" "$@"; }

# check <what> <seconds> <command...>: ok if the command succeeds in that time.
check() {
	local what=$1 deadline=$((SECONDS + $2))
	shift 2
	until "$@"; do
		if ((SECONDS >= deadline)); then
			echo "FAIL $what"
			failed=1
			return 0
		fi
		sleep 0.5
	done
	echo "ok   $what"
}

# start_driver <id> <name=host:port...>
start_driver() {
	local id=$1
	shift
	docker exec -d "$container" sh -c \
		'id=$1; shift; echo $$ >/tmp/$id.pid; exec /avahi-driver "$@" >/tmp/$id.log 2>&1' sh "$id" "$@"
}
stop_driver() { in_container sh -c 'kill -TERM "$(cat /tmp/$1.pid)"' sh "$1"; }
driver_gone() { in_container sh -c '! kill -0 "$(cat /tmp/$1.pid)" 2>/dev/null' sh "$1"; }
# announced_times <id> <name> <n>: the driver reported it as announced n times or more.
announced_times() {
	(($(in_container grep -c "^STATE $2 announced=true" "/tmp/$1.log" || true) >= $3))
}
driver_said() { in_container grep -qF -- "$2" "/tmp/$1.log"; }

browse() { in_container avahi-browse "$1" _tci._tcp 2>/dev/null || true; }

# resolved <name> <host> <address or ""> <port>
resolved() {
	browse -ptr | awk -F';' -v n="$1" -v h="$2" -v a="$3" -v p="$4" \
		'$1 == "=" && $4 == n && $7 == h && (a == "" || $8 == a) && $9 == p { found = 1 } END { exit !found }'
}
# listed <name...>: every one of them.
listed() {
	local list name
	list=$(browse -pt)
	for name in "$@"; do
		awk -F';' -v n="$name" '$4 == n { found = 1 } END { exit !found }' <<<"$list" || return 1
	done
}
# none_listed <name...>: not one of them, and avahi-browse itself works.
none_listed() {
	local list name
	list=$(in_container avahi-browse -pt _tci._tcp) || return 1
	for name in "$@"; do
		! awk -F';' -v n="$name" '$4 == n { found = 1 } END { exit !found }' <<<"$list" || return 1
	done
}
address_is() { [[ "$(in_container avahi-resolve -n "$1" 2>/dev/null | awk '{ print $2 }')" == "$2" ]]; }
avahi_gone() { ! in_container avahi-daemon -c; }
start_avahi() { in_container avahi-daemon --no-chroot -D; }

docker run -d --init --name "$container" --hostname "$host" "$image" sleep infinity >/dev/null
machine=$(in_container uname -m)
case $machine in
aarch64) export GOARCH=arm64 ;;
x86_64) export GOARCH=amd64 ;;
armv*) export GOARCH=arm GOARM=6 ;;
*) echo "no Go architecture known for $machine" >&2; exit 1 ;;
esac
CGO_ENABLED=0 GOOS=linux go build -o "$tmp/avahi-driver" ./internal/announce/avahitest
docker cp -q "$tmp/avahi-driver" "$container:/avahi-driver"

echo "installing avahi-daemon in the container"
if ! in_container sh -c 'export DEBIAN_FRONTEND=noninteractive
	apt-get update -qq && apt-get install -y -qq --no-install-recommends dbus avahi-daemon avahi-utils' >"$tmp/apt.log" 2>&1; then
	cat "$tmp/apt.log" >&2
	exit 1
fi
in_container sh -c 'mkdir -p /run/dbus && dbus-daemon --system --fork'
start_avahi

start_driver one local=localhost:40001 ip=192.0.2.10:40001 ip2=192.0.2.10:40002 host=radio.example.com:40001

check "1 local resolves to $host.local:40001" 15 resolved local "$host.local" "" 40001
check "1 ip resolves to tci-192-0-2-10.local, 192.0.2.10:40001" 15 resolved ip tci-192-0-2-10.local 192.0.2.10 40001
check "1 ip2 resolves to tci-192-0-2-10.local, 192.0.2.10:40002" 15 resolved ip2 tci-192-0-2-10.local 192.0.2.10 40002
check "2 host is listed" 10 listed host
check "2 tci-192-0-2-10.local has the address 192.0.2.10" 10 address_is tci-192-0-2-10.local 192.0.2.10

# Another port: to Avahi the very same name, host and port is no collision, it
# lets both programs publish the one record.
start_driver two local=localhost:40005
check "3 the same name again is announced as local #2" 15 driver_said two 'announced=true instance="local #2"'
stop_driver two
check "3 the second driver stops" 5 driver_gone two

in_container avahi-daemon -k
check "4 avahi-daemon is stopped" 10 avahi_gone
check "4 the driver says so" 10 driver_said one 'err="avahi-daemon is not running'
start_avahi
check "4 all four are listed again after a restart" 10 listed local ip ip2 host
for name in local ip ip2 host; do
	check "4 the driver announces $name again" 10 announced_times one "$name" 2
done

# Avahi does the same by itself when another host on the network has the name.
in_container avahi-set-host-name "$host-2"
check "6 local resolves to $host-2.local after the host is renamed" 15 resolved local "$host-2.local" "" 40001
check "6 the driver shows the new target" 10 driver_said one "STATE local announced=true instance=\"local\" target=\"$host-2.local\""
check "6 all four are still listed" 10 listed local ip ip2 host

stop_driver one
check "5 the driver stops" 5 driver_gone one
check "5 none is listed any more" 10 none_listed local ip ip2 host

if ((failed)); then
	echo "--- driver one"
	in_container cat /tmp/one.log || true
	echo "--- driver two"
	in_container cat /tmp/two.log || true
	echo "--- avahi-browse"
	browse -ptr
	exit 1
fi
echo "all ok"
