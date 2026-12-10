import type { Env } from "./env";
import type { IndexEntry, StateDocument } from "../shared/types";
import type { AuditEntry, FlushResult, WriteInput, WriteOutcome } from "./durable/state";
import type { DeviceApproval, DeviceInfo, DevicePoll, TokenIdentity, TokenSummary } from "./durable/tokens";

/**
 * Durable Object RPC return types are run through `Rpc.Serializable`, which
 * flattens discriminated unions (keys not shared by every member become
 * never). The runtime is fine; these interfaces give call sites the real
 * shape back.
 */
export interface StateStub {
  get(): Promise<StateDocument>;
  put(input: WriteInput): Promise<WriteOutcome>;
  patch(input: WriteInput): Promise<WriteOutcome>;
  reset(actor: string): Promise<StateDocument>;
  audit(limit?: number): Promise<AuditEntry[]>;
  /** Write the pending collaborative markdown draft back to R2. */
  flushCollab(): Promise<FlushResult>;
  /** Reset the Yjs document after a `.md` was replaced outside the editor. */
  onExternalMarkdownUpdate(sha256: string): Promise<void>;
}

export interface TokenStub {
  create(input: {
    id: string;
    name: string;
    prefix: string;
    email: string;
    sub: string;
    roles: Record<string, boolean>;
    expiresAt?: number | null;
  }): Promise<TokenSummary>;
  verify(id: string): Promise<TokenIdentity | null>;
  list(email: string): Promise<TokenSummary[]>;
  revoke(id: string, email: string): Promise<boolean>;
  startDevice(input: { name: string; ttlSeconds: number }): Promise<{
    deviceCode: string;
    userCode: string;
    expiresIn: number;
  }>;
  deviceFor(userCode: string): Promise<DeviceInfo | null>;
  approveDevice(input: {
    userCode: string;
    email: string;
    sub: string;
    roles: Record<string, boolean>;
  }): Promise<DeviceApproval>;
  pollDevice(deviceCode: string): Promise<DevicePoll>;
  signingSecret(): Promise<string>;
}

export interface RegistryStub {
  list(force?: boolean): Promise<IndexEntry[]>;
  refresh(): Promise<void>;
  upsert(entry: IndexEntry): Promise<void>;
  remove(name: string): Promise<void>;
}

export function stateStub(env: Env, name: string): StateStub {
  return env.STASH_STATE.get(env.STASH_STATE.idFromName(name)) as unknown as StateStub;
}

export function tokenStub(env: Env): TokenStub {
  return env.TOKENS.get(env.TOKENS.idFromName("tokens")) as unknown as TokenStub;
}

export function registryStub(env: Env): RegistryStub {
  return env.REGISTRY.get(env.REGISTRY.idFromName("stashes")) as unknown as RegistryStub;
}
