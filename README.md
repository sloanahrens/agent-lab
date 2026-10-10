# agent-lab

Go library and tools for agentic-AI capabilities around Gas Town. The first
component is the provider wrapper (`internal/llm`): every LLM call goes through
it, with tags, tiers, approvals, a monthly spend cap, retries and offline
replay. Design and plan: `docs/design.md`, `docs/plan.md`.
