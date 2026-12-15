defmodule WhatsappMcp.HttpPlugTest do
  use ExUnit.Case, async: true

  import Plug.Conn
  import Plug.Test

  alias WhatsappMcp.HttpPlug

  @url "http://127.0.0.1:4099/mcp"

  defp dispatch(conn), do: HttpPlug.call(conn, HttpPlug.init([]))

  defp post(body) do
    :post |> conn(@url, body) |> put_req_header("content-type", "application/json")
  end

  defp rpc(method, params \\ %{}) do
    conn = %{jsonrpc: "2.0", method: method, params: params, id: 7} |> Jason.encode!() |> post() |> dispatch()
    assert conn.status == 200
    assert ["application/json" <> _] = get_resp_header(conn, "content-type")
    assert %{"id" => 7, "jsonrpc" => "2.0"} = response = Jason.decode!(conn.resp_body)
    response
  end

  test "the supervised loopback listener serves requests after its caller exits" do
    {:ok, supervisor} = ExUnit.fetch_test_supervisor()
    caller = Task.async(fn -> HttpPlug.start_supervised([port: 0], supervisor) end)
    monitor = Process.monitor(caller.pid)
    assert {:ok, listener} = Task.await(caller)
    assert_receive {:DOWN, ^monitor, :process, _, reason} when reason in [:normal, :noproc]
    assert {:ok, {{127, 0, 0, 1}, port}} = ThousandIsland.listener_info(listener)
    assert port > 0

    response =
      Req.post!("http://127.0.0.1:#{port}/mcp",
        json: %{jsonrpc: "2.0", id: 1, method: "initialize"},
        retry: false
      )

    assert response.status == 200
    assert %{"id" => 1, "result" => %{"protocolVersion" => "2025-03-26"}} = response.body
  end

  test "initialize negotiates supported versions and defaults to 2025-03-26" do
    for version <- ["2025-03-26", "2024-11-05"] do
      assert rpc("initialize", %{protocolVersion: version})["result"]["protocolVersion"] == version
    end

    assert rpc("initialize", %{protocolVersion: "unknown"})["result"]["protocolVersion"] == "2025-03-26"
    assert rpc("initialize")["result"]["protocolVersion"] == "2025-03-26"
  end

  test "acknowledges initialized notifications" do
    conn = dispatch(post(~s({"jsonrpc":"2.0","method":"notifications/initialized"})))
    assert conn.status == 202
    assert Jason.decode!(conn.resp_body) == %{"status" => "ok"}
  end

  test "lists tools" do
    names = Enum.map(rpc("tools/list")["result"]["tools"], & &1["name"])
    assert Enum.sort(names) == ["tool_call", "tool_get", "tool_list"]
  end

  test "calls get_help" do
    assert [%{"type" => "text", "text" => text}] =
             rpc("tools/call", %{name: "get_help", arguments: %{}})["result"]["content"]

    assert text =~ "WhatsApp MCP Tools"
  end

  test "returns the JSON-RPC error for an unknown method" do
    assert rpc("unknown")["error"]["code"] == -32_601
  end

  test "requires a JSON content type before dispatch" do
    request = conn(:post, @url, ~s({"method":"notifications/initialized"}))
    assert dispatch(request).status == 415
    assert dispatch(put_req_header(request, "content-type", "text/plain")).status == 415
    assert dispatch(put_req_header(request, "content-type", "application/jsonp")).status == 415
  end

  test "rejects invalid JSON" do
    conn = dispatch(post("{"))
    assert conn.status == 400

    assert %{"jsonrpc" => "2.0", "id" => nil, "error" => %{"code" => -32_700, "message" => "Parse Error"}} =
             Jason.decode!(conn.resp_body)
  end

  test "rejects GET and unknown paths" do
    assert dispatch(conn(:get, @url)).status == 405
    assert dispatch(conn(:post, @url <> "/other")).status == 404
  end

  test "rejects non-loopback clients" do
    assert dispatch(%{post("{}") | remote_ip: {192, 0, 2, 1}}).status == 403
  end

  test "rejects a foreign Host" do
    assert dispatch(%{post("{}") | host: "localhost.example.org"}).status == 403
    assert dispatch(%{post("{}") | req_headers: [{"host", "example.org"}]}).status == 403
  end

  test "rejects foreign origins" do
    for origin <- ["https://localhost.example.org", "http://127.0.0.1@evil.example", "null"] do
      assert dispatch(put_req_header(post("{}"), "origin", origin)).status == 403
    end
  end

  test "allows localhost origins" do
    conn = conn(:post, "http://localhost:4099/mcp", ~s({"method":"notifications/initialized"}))
    conn = put_req_header(conn, "content-type", "Application/JSON; charset=utf-8")
    assert dispatch(put_req_header(conn, "origin", "http://localhost:3000")).status == 202
  end
end
