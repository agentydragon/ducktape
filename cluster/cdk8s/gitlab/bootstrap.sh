#!/bin/sh
set -eu
kubectl -n gitlab wait --for=condition=Ready pod -l app=toolbox,release=gitlab --timeout=600s
pod=$(kubectl -n gitlab get pods -l app=toolbox,release=gitlab -o jsonpath='{.items[0].metadata.name}')
kubectl -n gitlab exec "$pod" -c toolbox -- gitlab-rails runner /opt/gitlab-bootstrap/main.rb
