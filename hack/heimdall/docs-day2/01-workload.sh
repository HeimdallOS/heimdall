#!/bin/bash
# Starts the small workload and the availability probe.
source ~/day2/demo.sh
cd ~
run kubectl create deployment web --image=nginx:1.29 --replicas=4
run kubectl patch deployment web --patch "'{\"spec\":{\"template\":{\"spec\":{\"tolerations\":[{\"key\":\"node-role.kubernetes.io/control-plane\",\"operator\":\"Exists\",\"effect\":\"NoSchedule\"}]}}}}'"
run kubectl expose deployment web --type=NodePort --port=80 --overrides "'{\"spec\":{\"ports\":[{\"port\":80,\"nodePort\":30080}]}}'"
run kubectl create poddisruptionbudget web --selector=app=web --max-unavailable=1
run kubectl rollout status deployment web
run kubectl get pods -o wide
