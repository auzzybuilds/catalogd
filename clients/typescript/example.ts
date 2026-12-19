/**
 * Small end-to-end example for the Catalogd TypeScript client.
 *
 *   CATALOGD_URL=http://localhost:8080 CATALOGD_TOKEN=<token> \
 *     npx tsx clients/typescript/example.ts
 */
import { CatalogdClient, CatalogdError } from "./catalogd.ts";

// Read environment variables without requiring Node type definitions.
const env: Record<string, string | undefined> =
  (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env ?? {};

async function main(): Promise<void> {
  const client = new CatalogdClient({
    baseUrl: env.CATALOGD_URL ?? "http://localhost:8080",
    token: env.CATALOGD_TOKEN ?? "",
  });

  const me = await client.me();
  console.log(`signed in as ${me.username} (${me.role})`);

  const stats = await client.stats();
  console.log(`catalog has ${stats.assets} assets and ${stats.lineageEdges} lineage edges`);

  // Create an asset whose SQL definition builds lineage automatically.
  try {
    const asset = await client.createAsset({
      namespace: "marketing",
      name: "campaign_spend_daily",
      type: "table",
      description: "Daily ad spend by campaign, built from raw campaign events.",
      tags: ["marketing", "spend"],
      definition: "CREATE TABLE marketing.campaign_spend_daily AS\nSELECT channel, SUM(spend) AS total_spend\nFROM raw.campaigns\nGROUP BY channel",
    });
    console.log(`created ${asset.fullName} v${asset.version}`);
  } catch (err) {
    if (err instanceof CatalogdError && err.status === 409) {
      console.log("asset already exists, continuing");
    } else {
      throw err;
    }
  }

  const hits = await client.search({ q: "spend", limit: 5 });
  for (const hit of hits.hits) {
    console.log(`  ${hit.score.toFixed(2)}  ${hit.asset.fullName}  (${hit.matchedFields?.join(", ")})`);
  }

  const graph = await client.getLineage("marketing", "campaign_spend_daily", { depth: 1, columns: true });
  console.log(`lineage: ${graph.nodes.length} nodes, ${graph.edges.length} edges`);

  const check = await client.createCheck("marketing", "campaign_spend_daily", {
    name: "not_null_channel",
    kind: "not_null",
    description: "Every row must have a channel",
    config: { column: "channel" },
  });
  const run = await client.recordCheckRun("marketing", "campaign_spend_daily", check.id, {
    status: "pass",
    message: "0 NULL values found.",
    durationMs: 42,
  });
  console.log(`recorded check run ${run.id}: ${run.status}`);

  const audit = await client.listAudit({ resourceType: "asset", limit: 5 });
  for (const entry of audit.items) {
    console.log(`  ${entry.time}  ${entry.actor}  ${entry.action}  ${entry.resourceType}:${entry.resourceId}`);
  }
}

main().catch((err) => {
  console.error(err instanceof CatalogdError ? `Catalogd error ${err.status}: ${err.message}` : err);
  const proc = (globalThis as { process?: { exitCode?: number } }).process;
  if (proc) proc.exitCode = 1;
});
