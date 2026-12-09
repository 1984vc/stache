import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { existsSync } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";

const exec = promisify(execFile);

export interface StoredObject {
  key: string;
  uploaded?: string;
}

export interface ObjectStore {
  readonly label: string;
  put(key: string, file: string, contentType: string): Promise<void>;
  putJson(key: string, value: unknown): Promise<void>;
  getJson<T>(key: string): Promise<T | null>;
  list(prefix: string): Promise<StoredObject[]>;
  delete(key: string): Promise<void>;
}

function encodeKey(key: string): string {
  return key.split("/").map(encodeURIComponent).join("/");
}

/** R2 over the Cloudflare REST API, so CI does not need the AWS SDK. */
export class R2Store implements ObjectStore {
  readonly label: string;

  constructor(
    private readonly accountId: string,
    private readonly bucket: string,
    private readonly token: string,
  ) {
    this.label = `r2://${bucket}`;
  }

  private url(key?: string, query = ""): string {
    const base = `https://api.cloudflare.com/client/v4/accounts/${this.accountId}/r2/buckets/${this.bucket}/objects`;
    return (key ? `${base}/${encodeKey(key)}` : base) + query;
  }

  private headers(contentType?: string): Record<string, string> {
    const headers: Record<string, string> = { authorization: `Bearer ${this.token}` };
    if (contentType) headers["content-type"] = contentType;
    return headers;
  }

  async put(key: string, file: string, contentType: string): Promise<void> {
    const body = new Uint8Array(await readFile(file));
    const response = await fetch(this.url(key), {
      method: "PUT",
      headers: this.headers(contentType),
      body,
    });
    if (!response.ok) {
      throw new Error(`R2 put ${key} failed: ${response.status} ${await response.text()}`);
    }
  }

  async putJson(key: string, value: unknown): Promise<void> {
    const response = await fetch(this.url(key), {
      method: "PUT",
      headers: this.headers("application/json"),
      body: JSON.stringify(value, null, 2) + "\n",
    });
    if (!response.ok) {
      throw new Error(`R2 put ${key} failed: ${response.status} ${await response.text()}`);
    }
  }

  async getJson<T>(key: string): Promise<T | null> {
    const response = await fetch(this.url(key), { headers: this.headers() });
    if (response.status === 404) return null;
    if (!response.ok) {
      throw new Error(`R2 get ${key} failed: ${response.status} ${await response.text()}`);
    }
    return (await response.json()) as T;
  }

  async list(prefix: string): Promise<StoredObject[]> {
    const objects: StoredObject[] = [];
    let cursor: string | undefined;
    for (;;) {
      const query = new URLSearchParams({ prefix, per_page: "1000" });
      if (cursor) query.set("cursor", cursor);
      const response = await fetch(this.url(undefined, `?${query.toString()}`), {
        headers: this.headers(),
      });
      if (!response.ok) {
        throw new Error(`R2 list failed: ${response.status} ${await response.text()}`);
      }
      const body = (await response.json()) as {
        result?: { key: string; last_modified?: string }[];
        result_info?: { cursor?: string; is_truncated?: boolean };
      };
      for (const item of body.result ?? []) {
        objects.push({ key: item.key, uploaded: item.last_modified });
      }
      if (!body.result_info?.is_truncated || !body.result_info.cursor) break;
      cursor = body.result_info.cursor;
    }
    return objects;
  }

  async delete(key: string): Promise<void> {
    const response = await fetch(this.url(key), { method: "DELETE", headers: this.headers() });
    if (!response.ok && response.status !== 404) {
      throw new Error(`R2 delete ${key} failed: ${response.status}`);
    }
  }
}

/**
 * Local R2 through the wrangler CLI. This is what `wrangler dev` reads, so
 * `stache publish --local` gives you a working preview without credentials.
 */
export class LocalR2Store implements ObjectStore {
  readonly label: string;
  private readonly wrangler: string;

  constructor(
    private readonly root: string,
    private readonly bucket: string,
  ) {
    this.label = `local://${bucket}`;
    const local = path.join(root, "node_modules", ".bin", process.platform === "win32" ? "wrangler.cmd" : "wrangler");
    this.wrangler = existsSync(local) ? local : "wrangler";
  }

  private async run(args: string[]): Promise<string> {
    const result = await exec(this.wrangler, args, {
      cwd: this.root,
      maxBuffer: 32 * 1024 * 1024,
      env: { ...process.env, WRANGLER_SEND_METRICS: "false" },
    });
    return result.stdout;
  }

  async put(key: string, file: string, contentType: string): Promise<void> {
    await this.run([
      "r2",
      "object",
      "put",
      `${this.bucket}/${key}`,
      "--local",
      "--file",
      file,
      "--content-type",
      contentType,
    ]);
  }

  async putJson(key: string, value: unknown): Promise<void> {
    const dir = await mkdtemp(path.join(tmpdir(), "stache-"));
    const file = path.join(dir, "value.json");
    try {
      await writeFile(file, JSON.stringify(value, null, 2) + "\n", "utf8");
      await this.put(key, file, "application/json");
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
  }

  async getJson<T>(key: string): Promise<T | null> {
    try {
      const stdout = await this.run([
        "r2",
        "object",
        "get",
        `${this.bucket}/${key}`,
        "--local",
        "--pipe",
      ]);
      return JSON.parse(stdout) as T;
    } catch {
      return null;
    }
  }

  async list(_prefix: string): Promise<StoredObject[]> {
    return [];
  }

  async delete(key: string): Promise<void> {
    try {
      await this.run(["r2", "object", "delete", `${this.bucket}/${key}`, "--local"]);
    } catch {
      /* best effort */
    }
  }
}

export function createStore(root: string, local: boolean): ObjectStore {
  const bucket = process.env.STACHE_BUCKET ?? process.env.R2_BUCKET ?? "1984-stache";
  if (local) return new LocalR2Store(root, bucket);

  const accountId = process.env.CLOUDFLARE_ACCOUNT_ID ?? process.env.R2_ACCOUNT_ID;
  const token = process.env.CLOUDFLARE_API_TOKEN ?? process.env.R2_API_TOKEN;
  if (!accountId || !token) {
    throw new Error(
      "Set CLOUDFLARE_ACCOUNT_ID and CLOUDFLARE_API_TOKEN, or pass --local to publish into wrangler's local R2.",
    );
  }
  return new R2Store(accountId, bucket, token);
}
