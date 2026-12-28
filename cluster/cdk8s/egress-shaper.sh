#!/bin/sh
# Cap each interface's egress at the rate in the limits file (lines of "<interface> <Mbit/s>").
# The rules live in the kernel, so this only applies them and puts them back when they go
# missing, for example after Nebula recreates its interface. Exiting removes them, which
# restores the kernel's default queue.
set -eu

limits=$1

remove() {
  tc qdisc del dev "$1" root 2>/dev/null || true
}

remove_all() {
  while read -r dev _; do remove "$dev"; done <"$limits"
}

# The settings alone: `tc` also prints a packet counter and one class per active flow.
show() {
  tc qdisc show dev "$1" | sed 's/ direct_packets_stat [0-9]*//'
  tc class show dev "$1" | grep '^class htb'
}

apply() {
  remove "$1"
  tc qdisc add dev "$1" root handle 1: htb default 10
  # Small bursts: the provider drops short bursts even when the average is under its limit.
  tc class add dev "$1" parent 1: classid 1:10 htb rate "$2mbit" ceil "$2mbit" burst 32k cburst 32k quantum 1514
  tc qdisc add dev "$1" parent 1:10 handle 10: fq_codel
  show "$1" >"/tmp/$1"
  echo "$1: egress capped at $2 Mbit/s"
}

trap remove_all EXIT
trap 'exit 0' TERM INT

while read -r dev mbit; do apply "$dev" "$mbit"; done <"$limits"
touch /tmp/ready

while true; do
  sleep 30 &
  wait $!
  while read -r dev mbit; do
    show "$dev" 2>/dev/null | cmp -s - "/tmp/$dev" || apply "$dev" "$mbit"
  done <"$limits"
done
