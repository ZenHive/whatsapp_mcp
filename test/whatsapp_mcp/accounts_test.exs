defmodule WhatsappMcp.AccountsTest do
  use ExUnit.Case, async: true

  alias WhatsappMcp.TestSupport.DatabaseFixtures
  alias WhatsappMcp.Tools

  @moduletag :tmp_dir

  defp register(root, port, name) do
    dir = Path.join(root, to_string(port))
    File.mkdir_p!(Path.join(dir, "store"))
    File.write!(Path.join(dir, "account"), name <> "\n")
    Path.join(dir, "store/messages.db")
  end

  defp call(name, account, opts, args \\ %{}) do
    Tools.call_tool("tool_call", %{"account" => account, "name" => name, "arguments" => args}, opts)
  end

  test "discover aliases and keep implicit primary only for a single account", %{tmp_dir: root} do
    opts = [
      accounts_root: root,
      plug: fn conn ->
        assert conn.port == 8080
        Req.Test.json(conn, %{connected: true, phone: "111"})
      end
    ]

    assert {:ok, "primary"} = Tools.call_tool("tool_call", %{"name" => "list_accounts"}, opts)
    assert {:ok, status} = Tools.call_tool("get_bridge_status", %{}, opts)
    assert status =~ "Phone: 111"
    register(root, 18_082, "work")
    assert {:ok, "primary\nwork"} = Tools.call_tool("tool_call", %{"name" => "list_accounts"}, opts)
    assert {:ok, ^status} = call("get_bridge_status", "primary", opts)
    assert {:error, "Choose an account" <> _} = Tools.call_tool("tool_call", %{"name" => "list_chats"}, opts)
    assert {:error, "Choose an account" <> _} = Tools.call_tool("send_message", %{}, opts)
    assert {:error, "Pass account" <> _} = call("send_message", "primary", opts, %{"account" => "work"})

    for invalid <- [nil, "", "unknown", 18_082, "../work"] do
      assert {:error, "Unknown account:" <> _} = call("get_bridge_status", invalid, opts)
    end
  end

  test "concurrent reads and sends use matching databases and bridge ports", %{tmp_dir: root} do
    primary_db = Path.join(root, "primary.db")
    accounts = [{"primary", 8080}, {"home", 18_082}, {"work", 18_083}]

    for {name, port} <- accounts do
      {:ok, db} = Exqlite.Sqlite3.open(if name == "primary", do: primary_db, else: register(root, port, name))
      :ok = DatabaseFixtures.create_schema(db)
      :ok = DatabaseFixtures.insert_chat(db, "123@s.whatsapp.net", name, 1_700_000_000)
      :ok = Exqlite.Sqlite3.close(db)
    end

    tasks =
      for {name, port} <- accounts do
        Task.async(fn ->
          opts = [
            accounts_root: root,
            db_path: primary_db,
            plug: fn conn ->
              assert conn.port == port
              assert conn.host == if(name == "primary", do: "localhost", else: "127.0.0.1")

              case {conn.method, conn.request_path} do
                {"GET", "/api/health"} ->
                  Req.Test.json(conn, %{account: name, account_port: port, connected: true})

                {"POST", "/api/download"} ->
                  Req.Test.json(conn, %{
                    success: true,
                    filename: "file.jpg",
                    message: "Downloaded image",
                    path: "/#{name}/file.jpg"
                  })

                {"POST", "/api/send"} ->
                  Req.Test.json(conn, %{success: true, message: "Sent via #{name}"})
              end
            end
          ]

          assert {:ok, chats} = call("list_chats", name, opts)
          assert chats =~ name
          assert {:ok, result} = call("send_message", name, opts, %{"recipient" => "123", "message" => "test"})
          assert result =~ "Sent via #{name}"

          assert {:ok, download} =
                   call("download_media", name, opts, %{"message_id" => "msg", "chat_jid" => "123@s.whatsapp.net"})

          assert download =~ "/#{name}/file.jpg"
        end)
      end

    Task.await_many(tasks)
  end

  test "a mismatched or offline bridge never receives a write", %{tmp_dir: root} do
    register(root, 18_082, "work")

    for reply <- [%{account: "home", account_port: 18_082}, %{account: "work", account_port: 18_083}, :offline] do
      opts = [
        accounts_root: root,
        plug: fn conn ->
          assert conn.method == "GET"
          if reply == :offline, do: Req.Test.transport_error(conn, :econnrefused), else: Req.Test.json(conn, reply)
        end
      ]

      assert {:error, "Account work unavailable" <> _} =
               call("send_message", "work", opts, %{"recipient" => "123", "message" => "test"})
    end
  end

  test "duplicate or invalid mappings block routing", %{tmp_dir: root} do
    register(root, 18_082, "work")
    register(root, 18_083, "work")
    assert {:error, "Invalid or duplicate" <> _} = call("list_chats", "work", accounts_root: root)
    register(root, 18_083, "primary")
    assert {:error, "Invalid or duplicate" <> _} = call("list_chats", "primary", accounts_root: root)
    register(root, 18_083, "other")
    register(root, 8080, "third")
    assert {:error, "Invalid or duplicate" <> _} = call("list_chats", "third", accounts_root: root)
  end
end
