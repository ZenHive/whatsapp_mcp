defmodule WhatsappMcp.HttpPlug do
  @moduledoc "Loopback-only Streamable HTTP transport for WhatsApp MCP."

  use Plug.Router

  alias WhatsappMcp.Server

  plug(:check_local)
  plug(:match)
  plug(:dispatch)

  def start_link(opts \\ []) do
    Bandit.start_link(bandit_options(opts))
  end

  def start_supervised(opts, supervisor \\ WhatsappMcp.Supervisor) do
    Supervisor.start_child(supervisor, {Bandit, bandit_options(opts)})
  end

  defp bandit_options(opts) do
    [plug: __MODULE__, ip: {127, 0, 0, 1}, port: Keyword.get(opts, :port, 4099)]
  end

  defp check_local(conn, _opts) do
    local_ip = match?({127, _, _, _}, conn.remote_ip) or conn.remote_ip == {0, 0, 0, 0, 0, 0, 0, 1}

    if local_ip and String.downcase(conn.host, :ascii) in ["localhost", "127.0.0.1", "::1", "[::1]"] and
         local_header?(get_req_header(conn, "host"), ~r/\A(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?\z/i) and
         local_header?(get_req_header(conn, "origin"), ~r/\Ahttps?:\/\/(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?\z/i) do
      conn
    else
      conn |> send_resp(403, "Forbidden") |> halt()
    end
  end

  defp local_header?([], _pattern), do: true
  defp local_header?([value], pattern), do: Regex.match?(pattern, value)
  defp local_header?(_, _pattern), do: false

  get "/mcp" do
    conn |> put_resp_header("allow", "POST") |> send_resp(405, "Method Not Allowed")
  end

  post "/mcp" do
    with [type] <- get_req_header(conn, "content-type"),
         {:ok, "application", "json", _} <- Plug.Conn.Utils.content_type(type),
         {:ok, body, conn} <- read_body(conn),
         {:ok, message} <- Jason.decode(body) do
      case Server.handle_message(message) do
        {:reply, response} -> send_json(conn, 200, response)
        :noreply -> send_json(conn, 202, %{status: "ok"})
      end
    else
      {:more, _, conn} -> send_resp(conn, 413, "Payload Too Large")
      {:error, _} -> send_json(conn, 400, %{jsonrpc: "2.0", id: nil, error: %{code: -32_700, message: "Parse Error"}})
      _ -> send_resp(conn, 415, "Unsupported Media Type")
    end
  end

  match _ do
    send_resp(conn, 404, "Not Found")
  end

  defp send_json(conn, status, response) do
    conn |> put_resp_content_type("application/json") |> send_resp(status, Jason.encode!(response))
  end
end
