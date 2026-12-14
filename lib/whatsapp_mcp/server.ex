defmodule WhatsappMcp.Server do
  @moduledoc """
  MCP (Model Context Protocol) server implementation.

  Implements JSON-RPC 2.0 for stdio and HTTP transports.
  """

  use GenServer

  alias WhatsappMcp.Tools

  require Logger

  @protocol_version "2025-03-26"
  @server_name "whatsapp-mcp"
  @server_version "0.1.0"

  # Client API

  @doc """
  Starts the MCP server.
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(opts \\ []) do
    GenServer.start_link(__MODULE__, opts, name: __MODULE__)
  end

  # Server callbacks

  @impl true
  def init(_opts) do
    # Open raw stdout fd to bypass Erlang IO buffering.
    # When stdout is piped (e.g., Claude Desktop MCP), the Erlang IO system
    # may block-buffer output, causing the MCP client to timeout waiting
    # for responses. Raw file writes flush immediately.
    {:ok, stdout} = :file.open(~c"/dev/stdout", [:write, :binary, :raw])

    # Start reading from stdin in a linked task.
    # The task is linked so it will be terminated automatically when this
    # GenServer terminates - no need to store the PID in state.
    {:ok, _reader_pid} = Task.start_link(fn -> read_loop() end)

    {:ok, %{initialized: false, stdout: stdout}}
  end

  @impl true
  def terminate(reason, _state) do
    Logger.info("MCP Server terminating: #{inspect(reason)}")
    # The reader task is linked, so it terminates automatically with us.
    :ok
  end

  @impl true
  def handle_cast({:request, request}, state) do
    case handle_message(request) do
      {:reply, reply} ->
        send_response(reply, state.stdout)
        state = if request["method"] == "initialize", do: %{state | initialized: true}, else: state
        {:noreply, state}

      :noreply ->
        {:noreply, state}
    end
  end

  @doc "Dispatches a decoded JSON-RPC message without maintaining transport state."
  @spec handle_message(term()) :: {:reply, map()} | :noreply
  def handle_message(%{"method" => "initialize", "id" => id} = request) do
    version =
      case request["params"] do
        %{"protocolVersion" => v} when v in [@protocol_version, "2024-11-05"] -> v
        _ -> @protocol_version
      end

    result = %{
      "protocolVersion" => version,
      "capabilities" => %{
        "tools" => %{}
      },
      "serverInfo" => %{
        "name" => @server_name,
        "version" => @server_version
      }
    }

    {:reply, success_response(id, result)}
  end

  def handle_message(%{"method" => "notifications/initialized"}) do
    # Notification, no response needed
    :noreply
  end

  def handle_message(%{"method" => "tools/list", "id" => id}) do
    result = %{
      "tools" => Tools.list_tools()
    }

    {:reply, success_response(id, result)}
  end

  def handle_message(%{"method" => "tools/call", "id" => id, "params" => params}) do
    tool_name = params["name"]
    arguments = params["arguments"] || %{}

    result =
      case Tools.call_tool(tool_name, arguments) do
        {:ok, content} ->
          %{
            "content" => [
              %{
                "type" => "text",
                "text" => content
              }
            ]
          }

        {:error, reason} ->
          %{
            "content" => [
              %{
                "type" => "text",
                "text" => "Error: #{inspect(reason)}"
              }
            ],
            "isError" => true
          }
      end

    {:reply, success_response(id, result)}
  end

  def handle_message(%{"method" => method, "id" => id}) do
    {:reply, error_response(id, -32_601, "Method not found: #{method}")}
  end

  def handle_message(_request) do
    # Notification or malformed request, ignore
    :noreply
  end

  # Response helpers

  defp success_response(id, result) do
    %{
      "jsonrpc" => "2.0",
      "id" => id,
      "result" => result
    }
  end

  defp error_response(id, code, message) do
    %{
      "jsonrpc" => "2.0",
      "id" => id,
      "error" => %{
        "code" => code,
        "message" => message
      }
    }
  end

  defp send_response(response, stdout) do
    json = Jason.encode!(response)
    # Write directly to raw fd to bypass Erlang IO buffering.
    # When stdout is piped (e.g., Claude Desktop MCP), the Erlang IO system
    # may block-buffer, causing timeouts. Raw :file.write flushes immediately.
    :file.write(stdout, [json, ?\n])
  end

  # Stdin reader

  defp read_loop do
    case IO.gets("") do
      :eof ->
        Logger.info("EOF received, shutting down")
        System.stop(0)

      {:error, reason} ->
        Logger.error("Error reading stdin: #{inspect(reason)}")
        System.stop(1)

      line when is_binary(line) ->
        line |> String.trim() |> parse_and_dispatch()
        read_loop()
    end
  end

  defp parse_and_dispatch(""), do: :ok

  defp parse_and_dispatch(line) do
    case Jason.decode(line) do
      {:ok, request} ->
        GenServer.cast(__MODULE__, {:request, request})

      {:error, reason} ->
        Logger.warning("Failed to parse JSON: #{inspect(reason)}")
    end
  end
end
