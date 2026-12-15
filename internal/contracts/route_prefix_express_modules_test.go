package contracts

import "testing"

func TestJoinRouterPrefixes_ExpressMountThroughRequire(t *testing.T) {
	files := srcMap{
		"src/app.js": `const express = require('express');
const limiter = require('./middleware/limiter');

function createApp() {
  const app = express();
  const accountRoutes = require('./routes/accounts');
  const { invoiceRouter } = require('./routes/invoices');
  app.use('/api/', limiter);
  app.use('/api/accounts', accountRoutes);
  app.use('/api/invoices', requireAuth, invoiceRouter);
  app.use('/api/health', require('./routes/health'));
  return app;
}
module.exports = createApp;
`,
		"src/routes/accounts.js": `const express = require('express');
const router = express.Router();

router.post('/refresh', refresh);
router.get('/:id', getAccount);

module.exports = router;
`,
		"src/routes/invoices.js": `const router = require('express').Router();
router.get('/', list);
module.exports = { invoiceRouter: router };
`,
		"src/routes/health.js": `const router = require('express').Router();
router.get('/', (req, res) => res.send('ok'));
module.exports = router;
`,
	}
	ids := joinedIDs(t, files)
	wantIDs(t, ids,
		"http::POST::/api/accounts/refresh",
		"http::GET::/api/accounts/{p1}",
		"http::GET::/api/health",
	)
	if ids["http::POST::/refresh"] {
		t.Errorf("unprefixed POST /refresh should have been rewritten")
	}
}

func TestJoinRouterPrefixes_ExpressESMAndNestedRouters(t *testing.T) {
	files := srcMap{
		"server.ts": `import express from 'express';
import api from './api/index.js';
const app = express();
app.use('/api', api);
`,
		"api/index.ts": `import { Router } from 'express';
import users from './users';
const router = Router();
router.use('/users', users);
router.get('/ping', ping);
export default router;
`,
		"api/users.ts": `import { Router } from 'express';
const router = Router();
router.delete('/:id', remove);
export default router;
`,
	}
	wantIDs(t, joinedIDs(t, files),
		"http::GET::/api/ping",
		"http::DELETE::/api/users/{p1}",
	)
}

func TestJoinRouterPrefixes_ExpressRouterFactory(t *testing.T) {
	files := srcMap{
		"server.js": `const app = require('express')();
app.use('/api/reports/:reportId/exports', require('./routes/exports'));
`,
		"routes/exports.js": `const { Router } = require('express');
function makeExportRouter(opts) {
  const router = Router({ mergeParams: true });
  router.post('/', create);
  router.get('/:exportId', show);
  return router;
}
module.exports = makeExportRouter();
`,
	}
	wantIDs(t, joinedIDs(t, files),
		"http::POST::/api/reports/{p1}/exports",
		"http::GET::/api/reports/{p1}/exports/{p2}",
	)
}

func TestJoinRouterPrefixes_ExpressDoesNotCrossUnrelatedRouters(t *testing.T) {
	// Every route file names its router "router"; only the mounted one
	// takes the prefix, and a test mount does not count.
	files := srcMap{
		"app.js": `const orders = require('./routes/orders');
app.use('/api/orders', orders);
`,
		"routes/orders.js": `const router = require('express').Router();
router.get('/recent', recent);
module.exports = router;
`,
		"routes/unmounted.js": `const router = require('express').Router();
router.get('/orphan', orphan);
module.exports = router;
`,
		"test/orders.test.js": `const app = require('express')();
app.use('/scratch', require('../routes/orders'));
`,
	}
	ids := joinedIDs(t, files)
	wantIDs(t, ids, "http::GET::/api/orders/recent", "http::GET::/orphan")
	for _, bad := range []string{"http::GET::/api/orders/orphan", "http::GET::/scratch/recent"} {
		if ids[bad] {
			t.Errorf("unexpected %s", bad)
		}
	}
}
