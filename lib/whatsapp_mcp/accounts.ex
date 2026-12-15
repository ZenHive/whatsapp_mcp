defmodule WhatsappMcp.Accounts do
  @moduledoc """
  Resolves local account aliases to a matching bridge and SQLite store per request.
  Only the launcher creates accounts. Tool arguments never supply URLs or paths.
  """

  alias WhatsappMcp.Bridge

  @primary %{"primary" => :primary}

  def list(opts) do
    with {:ok, accounts} <- registry(opts) do
      {:ok, accounts |> Map.keys() |> Enum.sort() |> Enum.join("\n")}
    end
  end

  def resolve(args, opts) do
    with {:ok, accounts} <- registry(opts) do
      case Map.fetch(args, "account") do
        :error when map_size(accounts) == 1 -> {:ok, opts}
        :error -> {:error, "Choose an account with tool_call.account. Use list_accounts to see aliases."}
        {:ok, name} -> select(accounts, name, opts)
      end
    end
  end

  defp select(accounts, name, opts) do
    case Map.fetch(accounts, name) do
      :error ->
        {:error, "Unknown account: #{inspect(name)}. Use list_accounts."}

      {:ok, :primary} ->
        {:ok, opts}

      {:ok, {port, dir}} ->
        routed =
          Keyword.merge(opts, base_url: "http://127.0.0.1:#{port}/api", db_path: Path.join(dir, "store/messages.db"))

        case Bridge.health_check(Keyword.put(routed, :receive_timeout, 1500)) do
          {:ok, %{"account_port" => ^port, "account" => ^name}} -> {:ok, routed}
          _ -> {:error, "Account #{name} unavailable. Check bin/whatsapp-bridge-account #{port} #{name}."}
        end
    end
  end

  defp registry(opts) do
    root = Keyword.get(opts, :accounts_root, Application.get_env(:whatsapp_mcp, :accounts_root, "/data/whatsapp_mcp"))

    case File.ls(root) do
      {:error, :enoent} ->
        {:ok, @primary}

      {:error, _} ->
        {:error, "Cannot read WhatsApp accounts"}

      {:ok, entries} ->
        entries
        |> Enum.reject(&String.starts_with?(&1, ".new-"))
        |> Enum.reduce_while({:ok, @primary}, fn entry, {:ok, accounts} ->
          dir = Path.join(root, entry)

          case File.read(Path.join(dir, "account")) do
            {:error, reason} when reason in [:enoent, :enotdir] -> {:cont, {:ok, accounts}}
            {:ok, data} -> register(accounts, entry, dir, String.trim_trailing(data, "\n"))
            {:error, _} -> {:halt, {:error, "Cannot read WhatsApp account in #{dir}"}}
          end
        end)
    end
  end

  defp register(accounts, entry, dir, name) do
    with {port, ""} when port in 1024..65_535 and port != 8080 <- Integer.parse(entry),
         true <- Integer.to_string(port) == entry,
         true <- Regex.match?(~r/\A[a-z][a-z0-9_-]{0,31}\z/, name),
         false <- Map.has_key?(accounts, name) do
      {:cont, {:ok, Map.put(accounts, name, {port, dir})}}
    else
      _ -> {:halt, {:error, "Invalid or duplicate WhatsApp account in #{dir}"}}
    end
  end
end
