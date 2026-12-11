#!/bin/bash
# Asks the web service for a page every second through any node that answers
# and logs one line per attempt: time, 1 for success, 0 when no node answered.
log=${1:-$HOME/probe.log}
while true; do
  ok=0
  for ip in 10.5.0.2 10.5.0.3 10.5.0.4 10.5.0.5; do
    if curl -s -m 1 -o /dev/null http://$ip:30080/; then ok=1; break; fi
  done
  echo "$(date +%T) $ok" >> "$log"
  sleep 1
done
