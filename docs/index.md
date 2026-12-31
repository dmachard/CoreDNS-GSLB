---
hide:
  - navigation
  - toc
  - path
---

<h1 style="display: none;">Home</h1>

<div class="hero-card">
  <div class="hero-title">CoreDNS-GSLB</div>
  <div style="display: flex; justify-content: center; margin: 0.3rem 0 0.2rem 0;">
    <svg width="48" height="48" viewBox="0 0 70 70" aria-hidden="true">
      <defs>
        <linearGradient id="heroGslbDot" x1="0" y1="0" x2="1" y2="0">
          <stop offset="0%" stop-color="#FB923C"/>
          <stop offset="100%" stop-color="#EA580C"/>
        </linearGradient>
      </defs>
      <g fill="none" stroke="currentColor" stroke-linecap="round">
        <ellipse cx="35" cy="25" rx="25" ry="5" stroke-width="1.6" opacity=".65"/>
        <ellipse cx="35" cy="35" rx="30" ry="3" stroke-width="2" opacity=".8"/>
        <ellipse cx="35" cy="45" rx="25" ry="5" stroke-width="1.6" opacity=".65"/>
        <ellipse cx="35" cy="35" rx="8" ry="30" stroke-width="1.6" opacity=".55"/>
        <ellipse cx="35" cy="35" rx="18" ry="30" stroke-width="1.2" opacity=".45"/>
        <circle cx="35" cy="35" r="30" stroke-width="1.8" opacity=".75"/>
      </g>
      <circle cx="20" cy="25" r="4" fill="none" stroke="#EA580C" stroke-width="1.6"><animate attributeName="r" values="4;11" dur="2s" repeatCount="indefinite"/><animate attributeName="opacity" values=".8;0" dur="2s" repeatCount="indefinite"/></circle>
      <circle cx="20" cy="25" r="4" fill="url(#heroGslbDot)"><animate attributeName="r" values="3.5;6;3.5" dur="2s" repeatCount="indefinite"/></circle>
      <circle cx="45" cy="30" r="4" fill="none" stroke="#EA580C" stroke-width="1.6"><animate attributeName="r" values="4;11" dur="2s" begin="0.6s" repeatCount="indefinite"/><animate attributeName="opacity" values=".8;0" dur="2s" begin="0.6s" repeatCount="indefinite"/></circle>
      <circle cx="45" cy="30" r="4" fill="url(#heroGslbDot)"><animate attributeName="r" values="3.5;6;3.5" dur="2s" begin="0.6s" repeatCount="indefinite"/></circle>
      <circle cx="35" cy="50" r="4" fill="none" stroke="#EA580C" stroke-width="1.6"><animate attributeName="r" values="4;11" dur="2s" begin="1.2s" repeatCount="indefinite"/><animate attributeName="opacity" values=".8;0" dur="2s" begin="1.2s" repeatCount="indefinite"/></circle>
      <circle cx="35" cy="50" r="4" fill="url(#heroGslbDot)"><animate attributeName="r" values="3.5;6;3.5" dur="2s" begin="1.2s" repeatCount="indefinite"/></circle>
    </svg>
  </div>
  <p style="font-size: 1rem; max-width: 780px; margin: 0.35rem auto 1rem auto; line-height: 1.5;">
    An open-source Global Server Load Balancing (GSLB) plugin for CoreDNS. Efficient routing for VMs, bare-metal, and hybrid clouds.
  </p>
  <div style="display: flex; gap: 12px; justify-content: center; flex-wrap: wrap;">
    <a href="getting_started/" class="btn-primary">Get Started</a>
    <a href="download/" class="btn-secondary">Download</a>
  </div>
</div>

## Why CoreDNS-GSLB?

<div class="grid-2-cols">
  <div class="feature-box">
    <h3>No Vendor Lock-In</h3>
    <p>A lightweight, open-source alternative to expensive GSLB hardware. Route users to the closest backend using GeoIP (MaxMind or custom mapping) on standard VMs and bare metal.</p>
  </div>
  <div class="feature-box">
    <h3>Not Everything Runs in Kubernetes</h3>
    <p>CoreDNS-GSLB brings advanced global server load balancing to VMs, bare-metal servers, and hybrid cloud environments.</p>
  </div>
  <a href="healthchecks/" class="feature-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Modern Health Checks</h3>
    <p>Supports HTTP/S, TCP, ICMP, MySQL, gRPC, and custom Lua scripting to instantly reroute traffic when a backend fails.</p>
  </a>
  <a href="observability/" class="feature-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Prometheus Metrics</h3>
    <p>Monitor cluster health, active backends, latency, and routing decisions in real-time with built-in Prometheus metrics and dashboards.</p>
  </a>
  <a href="records/" class="feature-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Supported Records</h3>
    <p>Natively resolves and dynamically routes not only standard A/AAAA but also SRV, SVCB, HTTPS, TXT, and wildcard records for modern application delivery.</p>
  </a>
  <a href="discovery/" class="feature-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Backend Discovery</h3>
    <p>Automatically discovers backend endpoints from external registries like Consul, custom HTTP JSON APIs, or upstream DNS records.</p>
  </a>
  <a href="cluster_mode/" class="feature-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Cluster Mode</h3>
    <p>Coordinate health checks and status updates across multiple cluster instances, utilizing distributed locks to eliminate redundant probing.</p>
  </a>
  <a href="offloaded_probing/" class="feature-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Offloaded Probing</h3>
    <p>Isolate health check execution from your critical DNS resolution path to optimize resolver resources, or deploy dedicated probers to monitor restricted subnets.</p>
  </a>
</div>

## Explain Console

<div class="feature-box" style="text-align: center; padding: 1.25rem; margin-bottom: 2rem;">
  <p style="margin-top: 0;">Inspect live zones and backends, simulate DNS routing decisions in dry-run mode, and rewind state transitions in one click.</p>
  <img src="ui_demo.gif" alt="CoreDNS-GSLB Operations UI — Overview &amp; Explain" style="border-radius: 10px; max-width: 100%; border: 1px solid rgba(148,163,184,0.2);"/>
</div>

## Where to Start?

<div class="grid-container" style="grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));">
  <a href="getting_started/" class="feature-box step-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Getting Started</h3>
    <p>Run your first failover setup with Docker Compose.</p>
  </a>
  <a href="configuration/" class="feature-box step-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Configuration</h3>
    <p>Configure DNS zones, load balancing algorithms, and metrics.</p>
  </a>
  <a href="healthchecks/" class="feature-box step-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>Health Checks</h3>
    <p>Build robust healthcheck profiles for your endpoints.</p>
  </a>
  <a href="api/" class="feature-box step-box" style="text-decoration: none; color: inherit; display: block;">
    <h3>REST API &amp; Ops UI</h3>
    <p>Manage backends, simulate routing with explain/time-machine, inspect events, or open the embedded /ui dashboard.</p>
  </a>
</div>

<h2 style="margin-top: 4rem; margin-bottom: 1.5rem;">More DNS tools?</h2>

<div class="grid-2-cols" style="margin-top: 1rem;">
  <a href="https://github.com/dmachard/DNS-collector" target="_blank" class="feature-box dns-collector-box" style="text-decoration: none; color: inherit; display: block;">
    <h3 style="margin-top: 0;">DNS-collector</h3>
    <p style="margin-bottom: 0; font-size: 0.95rem; line-height: 1.5;">Grab your DNS logs, detect anomalies, analyze traffic patterns, and finally understand exactly what's happening on your network in real-time.</p>
  </a>
  <a href="https://github.com/dmachard/DNS-tester" target="_blank" class="feature-box dns-tester-box" style="text-decoration: none; color: inherit; display: block;">
    <h3 style="margin-top: 0;">DNS-tester</h3>
    <p style="margin-bottom: 0; font-size: 0.95rem; line-height: 1.5;">A comprehensive DNS testing and verification toolkit designed to validate DNS response behavior and performance under various network conditions.</p>
  </a>
</div>

<div style="text-align: center; margin-top: 3rem; opacity: 0.7; font-size: 0.9rem;">
  Released under the MIT License. Made by <a href="https://github.com/dmachard" target="_blank" style="color: inherit; text-decoration: underline;">@dmachard</a>
</div>
