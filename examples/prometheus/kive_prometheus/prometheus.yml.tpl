# This is free and unencumbered software released into the public domain.
# Anyone is free to copy, modify, publish, use, compile, sell, or distribute
# this software for any purpose. See the LICENSE file (The Unlicense).

global:
  scrape_interval: 15s
  evaluation_interval: 15s

{{ ruleFiles }}

scrape_configs:
  - job_name: prometheus
    sample_limit: 5000
    body_size_limit: 10MB
    static_configs:
      - targets: ['127.0.0.1:9090']
{{ scrapeConfigs }}
