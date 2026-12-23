---
title: Hosted MCP
order: 5
placeholder: true
---

# Hosted MCP

A [hosted server](../operating/hosted-server.md) serves projects over an HTTP API. Serving a project's plan to agents
over MCP from it is planned and not available yet: ralph's MCP server currently runs on your own machine, started by
Claude Code.

This page will cover:

- when to use the hosted endpoint, and when to work from a clone instead
- the endpoint's address
- creating an API key and keeping it in an environment variable
- adding the server to Claude Code and to other agent harnesses
- what read and write keys offer, and what the endpoint leaves out
- running it behind a reverse proxy with TLS
