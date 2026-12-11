#!/bin/bash
# Prints how many probe attempts succeeded and failed in a probe log.
log=${1:-$HOME/probe.log}
awk '{n++; if ($2==1) ok++; else {fail++; if (!first) first=$1; last=$1}} END {printf "attempts: %d, answered: %d, failed: %d", n, ok, fail; if (fail) printf " (first failure %s, last %s)", first, last; print ""}' "$log"
