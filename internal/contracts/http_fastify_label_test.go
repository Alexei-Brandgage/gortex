package contracts

import "testing"

func routeFrameworks(t *testing.T, file, src string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, c := range (&HTTPExtractor{}).Extract(file, []byte(src), nil, nil) {
		if c.Role == RoleProvider && c.Type == ContractHTTP {
			fw, _ := c.Meta["framework"].(string)
			out[c.ID] = fw
		}
	}
	return out
}

// app.get(...) in a file that imports Fastify is a Fastify route; the same
// call in an Express file (or one importing both) stays express.
func TestHTTPExtractor_FastifyRoutesLabelledFastify(t *testing.T) {
	fastify := routeFrameworks(t, "src/routes/app-reads.ts",
		"import type { FastifyInstance } from 'fastify';\n"+
			"export async function appReadRoutes(app: FastifyInstance) {\n"+
			"  app.get('/whoami', async () => ({}));\n"+
			"}\n")
	if fw := fastify["http::GET::/whoami"]; fw != "fastify" {
		t.Fatalf("fastify file: framework = %q, want fastify (%v)", fw, fastify)
	}

	express := routeFrameworks(t, "src/routes/users.js",
		"const express = require('express');\n"+
			"const router = express.Router();\n"+
			"router.get('/users', list);\n")
	if fw := express["http::GET::/users"]; fw != "express" {
		t.Fatalf("express file: framework = %q, want express (%v)", fw, express)
	}

	both := routeFrameworks(t, "src/bridge.js",
		"import express from 'express';\nimport fastifyExpress from '@fastify/express';\n"+
			"app.get('/x', h);\n")
	if fw := both["http::GET::/x"]; fw != "express" {
		t.Fatalf("mixed file: framework = %q, want express (%v)", fw, both)
	}
}
