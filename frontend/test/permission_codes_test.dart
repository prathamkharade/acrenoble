// Every permission code the app checks ('module.action' in lib/) must exist in the server's registry
// (backend/internal/platform/perm/registry.go). A typo would hide a button from every role, or show it to all.
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

Set<String> _serverCodes() {
  final src = File('../backend/internal/platform/perm/registry.go').readAsStringSync();
  const crud = ['view', 'create', 'edit', 'delete', 'export'];
  const crudApp = ['view', 'create', 'edit', 'delete', 'approve', 'export'];
  final codes = <String>{};
  for (final m in RegExp(r'\{"([a-z_]+)", "[a-z]+", (crudApp|crud|\[\]string\{([^}]*)\})').allMatches(src)) {
    final actions = switch (m.group(2)) {
      'crud' => crud,
      'crudApp' => crudApp,
      _ => [for (final a in m.group(3)!.split(',')) a.trim().toLowerCase()],
    };
    for (final a in actions) {
      codes.add('${m.group(1)}.$a');
    }
  }
  return codes;
}

void main() {
  test('every permission code used in lib/ exists on the server', () {
    final server = _serverCodes();
    expect(server.length, greaterThan(150), reason: 'registry parsed');
    final code = RegExp(r"'([a-z_]+\.(?:view|create|edit|delete|approve|export))'");
    final unknown = <String>{};
    var used = 0;
    for (final f in Directory('lib').listSync(recursive: true).whereType<File>()) {
      if (!f.path.endsWith('.dart') || f.path.contains('l10n${Platform.pathSeparator}gen')) continue;
      for (final m in code.allMatches(f.readAsStringSync())) {
        used++;
        if (!server.contains(m.group(1))) unknown.add('${m.group(1)} (${f.path})');
      }
    }
    expect(used, greaterThan(100));
    expect(unknown, isEmpty);
  });
}
