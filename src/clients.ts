import type { Env } from "./env";
import type { Identity, IndexEntry, Space, StateDocument } from "../shared/types";
import type { AuditEntry, CommentInput, CommentRecord, FlushResult, WriteInput, WriteOutcome } from "./durable/state";
import type {
  DeviceApproval,
  DeviceInfo,
  DevicePoll,
  OAuthClientRecord,
  OAuthGrantSummary,
  OAuthPendingRequest,
  OAuthTokenExchangeResult,
  TokenIdentity,
  TokenSummary,
} from "./durable/tokens";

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
  /** Upgrade a WebSocket connection (collab or real-time state subscription). */
  fetch(request: Request): Promise<Response>;
  listComments(): Promise<CommentRecord[]>;
  addComment(input: CommentInput): Promise<CommentRecord | null>;
  setCommentResolved(id: string, resolved: boolean, actor: string): Promise<CommentRecord | null>;
  deleteComment(id: string): Promise<boolean>;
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
  createWebSession(identity: Identity, ttlSeconds: number): Promise<{ id: string; expiresAt: string }>;
  getWebSession(id: string): Promise<Identity | null>;
  revokeWebSession(id: string): Promise<boolean>;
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
  registerOAuthClient(input: {
    clientName: string;
    redirectUris: string[];
    tokenEndpointAuthMethod: "none" | "client_secret_post" | "client_secret_basic";
  }): Promise<{ client: OAuthClientRecord; clientSecret?: string }>;
  getOAuthClient(clientId: string): Promise<OAuthClientRecord | null>;
  createOAuthRequest(input: {
    clientId: string;
    redirectUri: string;
    codeChallenge: string;
    state: string | null;
    scope: string;
    resource: string;
  }): Promise<OAuthPendingRequest>;
  getOAuthRequest(id: string): Promise<OAuthPendingRequest | null>;
  consumeOAuthRequest(id: string): Promise<OAuthPendingRequest | null>;
  createOAuthCode(input: {
    clientId: string;
    redirectUri: string;
    codeChallenge: string;
    resource: string;
    scope: string;
    email: string;
    sub: string;
    roles: Record<string, boolean>;
  }): Promise<string>;
  exchangeOAuthCode(input: {
    code: string;
    clientId: string;
    clientSecret?: string | null;
    redirectUri: string;
    codeVerifier: string;
    resource?: string | null;
  }): Promise<OAuthTokenExchangeResult>;
  refreshOAuthToken(input: {
    refreshToken: string;
    clientId: string;
    clientSecret?: string | null;
    resource?: string | null;
  }): Promise<OAuthTokenExchangeResult>;
  revokeOAuthToken(input: { token: string; clientId?: string | null }): Promise<boolean>;
  listOAuthGrants(email: string): Promise<OAuthGrantSummary[]>;
  revokeOAuthGrant(grantId: string, email: string): Promise<boolean>;
}

export interface RegistryStub {
  list(force?: boolean): Promise<IndexEntry[]>;
  listSpaces(force?: boolean): Promise<Space[]>;
  refresh(): Promise<void>;
  upsert(entry: IndexEntry): Promise<void>;
  remove(name: string): Promise<void>;
  upsertSpace(space: Space): Promise<void>;
  removeSpace(id: string): Promise<void>;
}

/**
 * Bump this when the catalog layout changes. It is mixed into the StashState
 * object id so a reused stache name cannot inherit an old state document,
 * audit log or collaborative draft from a wiped bucket.
 */
export const STATE_GENERATION = "v2";

export function stateObjectName(name: string): string {
  return `${STATE_GENERATION}:${name}`;
}

export function stateStub(env: Env, name: string): StateStub {
  return env.STASH_STATE.get(env.STASH_STATE.idFromName(stateObjectName(name))) as unknown as StateStub;
}

export function tokenStub(env: Env): TokenStub {
  return env.TOKENS.get(env.TOKENS.idFromName("tokens")) as unknown as TokenStub;
}

export function registryStub(env: Env): RegistryStub {
  return env.REGISTRY.get(env.REGISTRY.idFromName("stashes")) as unknown as RegistryStub;
}
