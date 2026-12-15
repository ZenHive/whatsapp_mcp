import Config

# Keep unit tests independent of accounts paired on the host.
config :whatsapp_mcp, :accounts_root, Path.expand("../tmp/test-accounts", __DIR__)
