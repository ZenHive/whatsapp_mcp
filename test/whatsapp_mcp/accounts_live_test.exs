defmodule WhatsappMcp.AccountsLiveTest do
  use ExUnit.Case, async: true

  alias WhatsappMcp.Tools

  @moduletag :integration

  test "one MCP routes status to two distinct paired numbers" do
    alias_name = required!("WHATSAPP_SECOND_ACCOUNT")
    primary = required!("WHATSAPP_PRIMARY_PHONE")
    secondary = required!("WHATSAPP_SECOND_PHONE")
    refute alias_name == "primary"
    refute primary == secondary

    for {account, phone} <- [{"primary", primary}, {alias_name, secondary}] do
      assert {:ok, status} =
               Tools.call_tool("tool_call", %{"name" => "get_bridge_status", "account" => account},
                 accounts_root: "/data/whatsapp_mcp"
               )

      assert status =~ "Bridge Status: Connected"
      assert "Phone: #{phone}" in String.split(status, "\n")
    end

    assert {:error, "Unknown account:" <> _} =
             Tools.call_tool("tool_call", %{"name" => "get_bridge_status", "account" => "invalid!"},
               accounts_root: "/data/whatsapp_mcp"
             )
  end

  defp required!(name) do
    case System.get_env(name) do
      value when value in [nil, ""] ->
        flunk(
          "Set WHATSAPP_SECOND_ACCOUNT, WHATSAPP_PRIMARY_PHONE and WHATSAPP_SECOND_PHONE from the paired WhatsApp accounts. See README.md under Multiple accounts."
        )

      value ->
        value
    end
  end
end
