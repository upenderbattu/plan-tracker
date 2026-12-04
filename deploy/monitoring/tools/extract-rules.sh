#!/bin/sh
# Turns the PrometheusRule into a plain Prometheus rule file for promtool.
# Usage: extract-rules.sh <prometheusrule.yaml> > rules.yaml
sed -n '/^spec:/,$p' "$1" | sed '1d; s/^  //'
