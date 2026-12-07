import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';

final askSettingsProvider = FutureProvider.autoDispose<Map<String, dynamic>>(
  (ref) => ref.read(entityApiProvider).get('/v1/ask/settings'),
);

/// "Ask your farm" (M10c-B8): questions in plain words answered by an AI model (Claude) from the farm's own
/// records. Off until an admin turns it on after reading what is sent where. Every answer is labelled as AI.
/// The conversation lives on this screen only; neither the app nor the server keeps it.
class AskPage extends ConsumerStatefulWidget {
  const AskPage({super.key});

  @override
  ConsumerState<AskPage> createState() => _AskPageState();
}

class _Turn {
  _Turn(this.q);
  final String q;
  String? a;
  List<String> tools = const [];
  String? error;
}

class _AskPageState extends ConsumerState<AskPage> {
  final _input = TextEditingController();
  final _scroll = ScrollController();
  final _turns = <_Turn>[];
  bool _busy = false;

  @override
  void dispose() {
    _input.dispose();
    _scroll.dispose();
    super.dispose();
  }

  Future<void> _ask() async {
    final q = _input.text.trim();
    if (q.isEmpty || _busy) return;
    final t = _Turn(q);
    setState(() {
      _turns.add(t);
      _busy = true;
      _input.clear();
    });
    _toEnd();
    final history = [
      for (final x in _turns.where((x) => x != t && x.a != null).toList().reversed.take(6).toList().reversed)
        {'q': x.q, 'a': x.a},
    ];
    try {
      final r = await ref.read(entityApiProvider).post('/v1/ask', {'question': q, 'history': history});
      t.a = r['answer'] as String? ?? '';
      t.tools = (r['tools'] as List? ?? const []).cast<String>();
    } catch (e) {
      t.error = ApiException.from(e).message;
    }
    if (!mounted) return;
    setState(() => _busy = false);
    ref.invalidate(askSettingsProvider);
    _toEnd();
  }

  void _toEnd() => WidgetsBinding.instance.addPostFrameCallback((_) {
    if (_scroll.hasClients) {
      _scroll.animateTo(
        _scroll.position.maxScrollExtent,
        duration: const Duration(milliseconds: 200),
        curve: Curves.easeOut,
      );
    }
  });

  Future<void> _setEnabled(bool on) async {
    final l = AppLocalizations.of(context);
    if (on) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          title: Text(l.askConsentTitle),
          content: SingleChildScrollView(child: Text(l.askConsentBody)),
          actions: [
            TextButton(onPressed: () => Navigator.pop(ctx, false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('ask-consent-ok'),
              onPressed: () => Navigator.pop(ctx, true),
              child: Text(l.askTurnOn),
            ),
          ],
        ),
      );
      if (ok != true) return;
    }
    try {
      await ref.read(entityApiProvider).put('/v1/ask/settings', {'enabled': on});
    } catch (e) {
      if (mounted) showError(context, ApiException.from(e).message);
    }
    ref.invalidate(askSettingsProvider);
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final s = ref.watch(askSettingsProvider);
    final canEdit = ref.watch(canProvider('settings.edit'));
    final enabled = s.value?['enabled'] == true;
    return Scaffold(
      appBar: AppBar(
        title: Text(l.askFarm),
        actions: [
          if (enabled && canEdit)
            PopupMenuButton<String>(
              key: const Key('ask-menu'),
              onSelected: (_) => _setEnabled(false),
              itemBuilder: (_) => [PopupMenuItem(value: 'off', child: Text(l.askTurnOff))],
            ),
        ],
      ),
      body: ContentWidth(
        child: s.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
          data: (st) {
            if (st['available'] != true) return EmptyState(icon: Icons.smart_toy_outlined, title: l.askNotSetUp);
            if (!enabled) {
              return ListView(
                children: [
                  EmptyState(
                    icon: Icons.smart_toy_outlined,
                    title: l.askOff,
                    message: canEdit ? l.askConsentBody : l.askOffMember,
                    action: canEdit
                        ? FilledButton.icon(
                            key: const Key('ask-turn-on'),
                            onPressed: () => _setEnabled(true),
                            icon: const Icon(Icons.power_settings_new),
                            label: Text(l.askTurnOn),
                          )
                        : null,
                  ),
                ],
              );
            }
            return Column(
              children: [
                Expanded(
                  child: _turns.isEmpty
                      ? ListView(
                          children: [
                            EmptyState(icon: Icons.chat_bubble_outline, title: l.askEmpty, message: l.askExamples),
                          ],
                        )
                      : ListView.builder(
                          controller: _scroll,
                          padding: const EdgeInsets.all(Tokens.md),
                          itemCount: _turns.length,
                          itemBuilder: (_, i) => _TurnView(_turns[i]),
                        ),
                ),
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: Tokens.md),
                  child: Text(
                    l.askUsed(st['used_today'] as int? ?? 0, st['daily_limit'] as int? ?? 0),
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                ),
                SafeArea(
                  top: false,
                  child: Padding(
                    padding: const EdgeInsets.all(Tokens.sm),
                    child: Row(
                      children: [
                        Expanded(
                          child: TextField(
                            key: const Key('ask-input'),
                            controller: _input,
                            maxLength: 1000,
                            minLines: 1,
                            maxLines: 4,
                            textInputAction: TextInputAction.send,
                            onSubmitted: (_) => _ask(),
                            decoration: InputDecoration(hintText: l.askHint, counterText: ''),
                          ),
                        ),
                        const SizedBox(width: Tokens.sm),
                        IconButton.filled(
                          key: const Key('ask-send'),
                          tooltip: l.askSend,
                          onPressed: _busy ? null : _ask,
                          icon: _busy
                              ? const SizedBox.square(dimension: 20, child: CircularProgressIndicator(strokeWidth: 2))
                              : const Icon(Icons.send),
                        ),
                      ],
                    ),
                  ),
                ),
              ],
            );
          },
        ),
      ),
    );
  }
}

class _TurnView extends StatelessWidget {
  const _TurnView(this.t);
  final _Turn t;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final cs = Theme.of(context).colorScheme;
    final tt = Theme.of(context).textTheme;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Align(
          alignment: AlignmentDirectional.centerEnd,
          child: Card(
            color: cs.primaryContainer,
            child: Padding(
              padding: const EdgeInsets.all(Tokens.sm),
              child: Text(t.q, style: TextStyle(color: cs.onPrimaryContainer)),
            ),
          ),
        ),
        if (t.a == null && t.error == null)
          const Padding(padding: EdgeInsets.all(Tokens.sm), child: LinearProgressIndicator())
        else if (t.error != null)
          ListTile(
            leading: Icon(Icons.error_outline, color: cs.error),
            title: Text(t.error!),
          )
        else
          Card(
            key: const Key('ask-answer'),
            child: Padding(
              padding: const EdgeInsets.all(Tokens.sm),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Wrap(
                    spacing: Tokens.xs,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      Icon(Icons.smart_toy_outlined, size: 16, color: cs.secondary),
                      Text(l.askAiLabel, style: tt.labelSmall?.copyWith(color: cs.secondary)),
                    ],
                  ),
                  const SizedBox(height: Tokens.xs),
                  SelectableText(t.a!),
                  if (t.tools.isNotEmpty) ...[
                    const SizedBox(height: Tokens.xs),
                    Text(l.askLookedAt(t.tools.toSet().join(', ')), style: tt.bodySmall),
                  ],
                ],
              ),
            ),
          ),
        const SizedBox(height: Tokens.sm),
      ],
    );
  }
}
