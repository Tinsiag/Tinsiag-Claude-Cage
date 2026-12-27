package io.github.leexeo.cage.mobile;

import android.content.Context;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;

// Computers of the same Tailscale account. They need no relay and no pairing
// code, so the saved address takes the place of the relay.
final class Tailscale {
    private static final String PREFIX = "tailscale:";
    // Sealed with the address and the computer's key, which are what it protects.
    static final String SAVED = "tailscale";

    private Tailscale() {}

    static boolean is(String relay) { return relay != null && relay.startsWith(PREFIX); }
    static String relay(String address) { return PREFIX + address; }
    static String address(String relay) { return relay.substring(PREFIX.length()); }

    // Mobile carriers use Tailscale's IPv4 range too. Only an active VPN on this
    // phone may supply the address that a connection starts from.
    @SuppressWarnings("deprecation")
    static String own(Context context) {
        ConnectivityManager manager = context.getSystemService(ConnectivityManager.class);
        StringBuilder found = new StringBuilder();
        for (Network network : manager.getAllNetworks()) {
            NetworkCapabilities kind = manager.getNetworkCapabilities(network);
            LinkProperties link = manager.getLinkProperties(network);
            if (kind == null || link == null || !kind.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) continue;
            for (LinkAddress address : link.getLinkAddresses()) {
                if (found.length() > 0) found.append(',');
                found.append(address.getAddress().getHostAddress());
            }
        }
        return found.toString();
    }

    static int message(Exception error) {
        String reason = String.valueOf(error.getMessage());
        if (reason.contains("tailscale-address")) return R.string.tailscale_address;
        if (reason.contains("tailscale-offline")) return R.string.tailscale_offline;
        if (reason.contains("tailscale-name")) return R.string.tailscale_name;
        if (reason.contains("tailscale-account")) return R.string.tailscale_account;
        if (reason.contains("tailscale-device")) return R.string.tailscale_device;
        if (reason.contains("tailscale-removed")) return R.string.tailscale_removed;
        if (reason.contains("tailscale-confirm")) return R.string.tailscale_confirm;
        if (reason.contains("tailscale-locked")) return R.string.tailscale_locked;
        if (reason.contains("tailscale-full")) return R.string.tailscale_full;
        if (reason.contains("tailscale-identity")) return R.string.tailscale_identity;
        return R.string.tailscale_unreachable;
    }
}
