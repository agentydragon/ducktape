#!/bin/sh
set -eu
# The chart gives its backup Job's pods the same labels. A finished one is never Ready again.
selector='app=toolbox,release=gitlab,!job-name'
kubectl -n gitlab wait --for=condition=Ready pod -l "$selector" --timeout=600s
pod=$(kubectl -n gitlab get pods -l "$selector" -o jsonpath='{.items[0].metadata.name}')
kubectl -n gitlab exec "$pod" -c toolbox -- gitlab-rails runner /opt/gitlab-bootstrap/main.rb
