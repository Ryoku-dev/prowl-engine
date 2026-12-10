import {
  CodeOperation,
  CodeCargoPackageFeatures,
  CodeRustCfg,
  CodeReferenceOffset,
  OrchestratorMcpFailure,
  PositiveInt,
} from "@hyakki/contracts";
import * as Schema from "effect/Schema";
import { McpSchema, Tool, Toolkit } from "effect/ai";

import * as ProwlService from "../../../prowl/ProwlService.ts";
import * as McpInvocationContext from "../../McpInvocationContext.ts";

const CodeSearch = Tool.make("hyakki_code_search", {
  description:
    "Search the calling thread's project or worktree with Hyakki's local code index. Use folders to list tracked folders and pass folder to select one. Use search for semantic code search, find for symbols, definition for a symbol body, references for uses, outline for file structure, callers or callees for relationships, impact for dependent files, entrypoints or tests for related files, knowledge-list or knowledge-show for accepted knowledge, knowledge-lint to check knowledge and its anchors, knowledge-proposals and knowledge-proposal-show to review proposals, context for a bounded cited packet, overview for the repository map, and status for index status. Indexing happens on first use.",
  parameters: Schema.Struct({
    operation: CodeOperation,
    query: Schema.optional(Schema.String.check(Schema.isMaxLength(4000))),
    folder: Schema.optional(Schema.String.check(Schema.isMaxLength(4096))),
    reference_cursor: Schema.optional(
      Schema.String.check(Schema.isMinLength(1), Schema.isMaxLength(8192)),
    ).annotate({
      description:
        "For references, pass next_cursor when returned; otherwise use next_offset and generation. Do not combine cursor with offset or generation. Keep the same page limit.",
    }),
    reference_generation: Schema.optional(Schema.String.check(Schema.isMaxLength(128))).annotate({
      description:
        "For references with a nonzero offset, pass generation from the previous result; restart at offset 0 if it expires.",
    }),
    reference_offset: Schema.optional(CodeReferenceOffset).annotate({
      description: "For references, pass next_offset from the previous result.",
    }),
    reference_limit: Schema.optional(PositiveInt.check(Schema.isLessThanOrEqualTo(200))).annotate({
      description: "Maximum references per page (default 40, maximum 200).",
    }),
    cargo_package_features: Schema.optional(CodeCargoPackageFeatures).annotate({
      description:
        "For references, resolved enabled feature arrays keyed by project-relative Cargo.toml paths. Omit packages whose features are unknown. Do not combine with cargo_features; keep the map unchanged across pages.",
    }),
    rust_cfg: Schema.optional(CodeRustCfg).annotate({
      description:
        "For references, the complete non-feature Rust configuration for the selected build, as entries from rustc --print cfg plus applicable custom --cfg flags. Omit if unknown; keep unchanged across pages.",
    }),
    cargo_features: Schema.optional(
      Schema.Array(Schema.String.check(Schema.isMinLength(1), Schema.isMaxLength(128))).check(
        Schema.isMaxLength(256),
      ),
    ).annotate({
      description:
        "For references, the complete resolved enabled Cargo feature set; omit when unknown. Use an empty array if none are enabled, and keep it unchanged across pages.",
    }),
  }),
  success: Schema.Struct({ result: Schema.Json }),
  failure: OrchestratorMcpFailure,
  failureMode: "return",
  dependencies: [McpInvocationContext.McpInvocationContext, ProwlService.ProwlService],
})
  .annotate(Tool.Readonly, true)
  .annotate(Tool.Destructive, false)
  .annotate(McpSchema.EnabledWhen, McpInvocationContext.hiddenFromOutsideClients);

export const ProwlToolkit = Toolkit.make(CodeSearch);
