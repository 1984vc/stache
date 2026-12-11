import { describe, expect, it } from "vitest";
import { APP_JS } from "../src/pages/app-js";
import { FRAME_JS } from "../src/pages/frame";
import { SDK_SOURCE } from "../src/sdk";

describe("inline page scripts", () => {
  it("parse without syntax errors", () => {
    expect(() => new Function(APP_JS)).not.toThrow();
    expect(() => new Function(FRAME_JS)).not.toThrow();
    expect(() => new Function(SDK_SOURCE)).not.toThrow();
  });
});
