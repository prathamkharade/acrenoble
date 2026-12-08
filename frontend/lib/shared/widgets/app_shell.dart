import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/router.dart';
import '../../app/theme/app_theme.dart';
import '../../core/access/org_access.dart';
import '../../core/offline/connectivity.dart';
import '../../core/offline/outbox.dart';
import '../../l10n/gen/app_localizations.dart';

/// Adaptive navigation: bottom bar (phones) → rail (tablets) → extended rail
/// (desktop web). Same destinations everywhere = predictable navigation.
class AppShell extends ConsumerWidget {
  const AppShell({super.key, required this.shell});

  final StatefulNavigationShell shell;

  void _go(int branch) => shell.goBranch(branch, initialLocation: branch == shell.currentIndex);

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final width = MediaQuery.sizeOf(context).width;
    // Tabs the role cannot view are left out (TODO 20); the server still refuses their data.
    final tabs = ref.watch(visibleTabsProvider);
    final selected = tabs.indexOf(shell.currentIndex);
    if (selected < 0) {
      // Deep link / role change onto a hidden tab: go Today.
      WidgetsBinding.instance.addPostFrameCallback((_) => shell.goBranch(0));
    }
    final shown = [for (final i in tabs) destinations[i]];
    final online = ref.watch(onlineProvider).value ?? true;
    ref.watch(outboxProvider); // start replaying queued writes
    ref.listen(outboxFailureProvider, (_, next) {
      final f = next.value;
      if (f == null) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          duration: const Duration(seconds: 10),
          showCloseIcon: true,
          content: Text(AppLocalizations.of(context).notSynced(f.$2.message)),
        ),
      );
    });
    final body = Column(
      children: [
        if (!online) const OfflineBanner(),
        const PlanBanner(),
        Expanded(child: shell),
      ],
    );

    if (width < Tokens.compact) {
      return Scaffold(
        body: body,
        bottomNavigationBar: NavigationBar(
          selectedIndex: selected < 0 ? 0 : selected,
          onDestinationSelected: (i) => _go(tabs[i]),
          destinations: [
            for (final d in shown)
              NavigationDestination(icon: Icon(d.icon), selectedIcon: Icon(d.selected), label: _tabLabel(context, d.label)),
          ],
        ),
      );
    }
    return Scaffold(
      body: Row(
        children: [
          NavigationRail(
            extended: width >= Tokens.expanded,
            selectedIndex: selected < 0 ? 0 : selected,
            onDestinationSelected: (i) => _go(tabs[i]),
            labelType: width >= Tokens.expanded ? NavigationRailLabelType.none : NavigationRailLabelType.all,
            destinations: [
              for (final d in shown)
                NavigationRailDestination(icon: Icon(d.icon), selectedIcon: Icon(d.selected), label: Text(_tabLabel(context, d.label))),
            ],
          ),
          const VerticalDivider(width: 1),
          Expanded(child: body),
        ],
      ),
    );
  }
}

class OfflineBanner extends ConsumerWidget {
  const OfflineBanner({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final scheme = Theme.of(context).colorScheme;
    return Semantics(
      liveRegion: true,
      child: Material(
        color: scheme.tertiaryContainer,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.sm),
          child: ValueListenableBuilder<int>(
            valueListenable: ref.watch(outboxProvider).pending,
            builder: (_, n, _) => Row(
              children: [
                Icon(Icons.cloud_off, size: 18, color: scheme.onTertiaryContainer),
                const SizedBox(width: Tokens.sm),
                Expanded(
                  child: Text(
                    n == 0
                        ? 'You are offline. Changes will sync when you reconnect.'
                        : 'Offline — $n change(s) waiting to sync.',
                    style: TextStyle(color: scheme.onTertiaryContainer),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Plan expired (TODO 10): a warning during the 14-day grace, then "read-only" once writes are refused.
class PlanBanner extends ConsumerWidget {
  const PlanBanner({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final a = ref.watch(orgAccessProvider).value;
    if (a == null || a.planState == 'ok') return const SizedBox.shrink();
    final l = AppLocalizations.of(context);
    final scheme = Theme.of(context).colorScheme;
    final expired = a.planState == 'expired';
    final until = a.planExpiresAt?.add(const Duration(days: 14));
    final d = until == null
        ? ''
        : '${until.year}-${until.month.toString().padLeft(2, '0')}-${until.day.toString().padLeft(2, '0')}';
    return Semantics(
      liveRegion: true,
      child: Material(
        key: const Key('plan-banner'),
        color: expired ? scheme.errorContainer : scheme.secondaryContainer,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.sm),
          child: Row(
            children: [
              Icon(
                expired ? Icons.lock_outline : Icons.schedule,
                size: 18,
                color: expired ? scheme.onErrorContainer : scheme.onSecondaryContainer,
              ),
              const SizedBox(width: Tokens.sm),
              Expanded(
                child: Text(
                  expired ? l.planExpiredBanner : l.planGraceBanner(d),
                  style: TextStyle(color: expired ? scheme.onErrorContainer : scheme.onSecondaryContainer),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// Tab names in the app language (router.dart keeps the English label as the key).
String _tabLabel(BuildContext context, String key) {
  final l = AppLocalizations.of(context);
  return switch (key) {
    'Today' => l.today,
    'Farm' => l.farm,
    'Work' => l.work,
    'Money' => l.money,
    'Settings' => l.settings,
    'Animals' => l.animals,
    _ => key,
  };
}
