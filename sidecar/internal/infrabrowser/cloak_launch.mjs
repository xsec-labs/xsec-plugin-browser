import path from "node:path";
import { pathToFileURL } from "node:url";

console.log = (...args) => console.error(...args);
console.debug = (...args) => console.error(...args);

function resolvePackage(name) {
  const root = process.env.XSEC_NODE_MODULE_ROOT || process.cwd();
  // The temporary launcher lives outside the workspace, so normal ESM
  // package resolution cannot see the app's node_modules. Also, cloakbrowser
  // is ESM-only and intentionally does not export package.json for
  // require.resolve. Resolve its declared entrypoint explicitly from the
  // selected node_modules root.
  return pathToFileURL(path.join(root, "node_modules", name, "dist", "index.js")).href;
}

let buildLaunchOptions;
let ensureBinary;
try {
  ({ buildLaunchOptions, ensureBinary } = await import("cloakbrowser"));
} catch (error) {
  try {
    const cloak = await import(resolvePackage("cloakbrowser"));
    ({ buildLaunchOptions, ensureBinary } = cloak.default ?? cloak);
  } catch {
    throw new Error(`cloakbrowser is required: ${error.message}`);
  }
}

const options = JSON.parse(process.argv[2] ?? "{}");

// Write the result and exit: cloakbrowser starts background update checks that
// would otherwise keep this short-lived process attached to the network.
function finish(result) {
  process.stdout.write(JSON.stringify(result), () => process.exit(0));
}

if (options.ensureOnly) {
  // Only make sure the Chromium binary is in the cache (downloads it on first use).
  finish({ executablePath: await ensureBinary(), args: [], env: {} });
} else {
  const launch = await buildLaunchOptions(options);
  finish({
    executablePath: launch.executablePath,
    args: launch.args ?? [],
    env: launch.env ?? {},
  });
}
