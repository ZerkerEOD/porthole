import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/models.dart';
import 'package:porthole/widgets/session_tile.dart';

Session sess(String id, {String status = 'idle', String? updated, String? started, bool running = true}) => Session.fromJson({
      'key': 'claude:$id',
      'id': id,
      'provider': 'claude',
      'status': status,
      'running': running,
      'updated_at': ?updated,
      'started_at': ?started,
    });

List<String> ids(Iterable<Session> l) => [for (final s in l) s.id];

void main() {
  test('sessions that wait are in the order they finished, the latest on top', () {
    // An old session that worked a minute ago is above a new one that
    // finished this morning.
    final l = [
      sess('new', started: '2026-12-13T14:00:00Z', updated: '2026-12-13T14:02:00Z'),
      sess('old', started: '2026-12-03T17:00:00Z', updated: '2026-12-13T18:21:00Z'),
      sess('mid', started: '2026-12-09T09:00:00Z', updated: '2026-12-13T15:08:00Z'),
    ]..sort(runningOrder);
    expect(ids(l), ['old', 'mid', 'new']);
  });

  test('a session that needs an answer is above every other', () {
    final l = [
      sess('a', updated: '2026-12-13T18:00:00Z'),
      sess('ask', status: 'waiting_permission', updated: '2026-12-13T09:00:00Z'),
    ]..sort(runningOrder);
    expect(ids(l), ['ask', 'a']);
  });

  test('equal times have one order, whatever order the list came in', () {
    final same = [
      for (final id in ['c', 'a', 'd', 'b']) sess(id, updated: '2026-12-13T12:00:00Z', started: '2026-12-13T11:00:00Z'),
      sess('later', updated: '2026-12-13T12:00:00Z', started: '2026-12-13T11:30:00Z'),
      sess('none'),
    ];
    final want = ['later', 'a', 'b', 'c', 'd', 'none'];
    expect(ids([...same]..sort(runningOrder)), want);
    expect(ids([...same.reversed]..sort(runningOrder)), want);
    expect(ids([...same]..sort(recentOrder)), want);
  });

  test('working sessions keep their places while they work', () {
    List<Session> at(String aTime, String bTime) => [
          sess('a', status: 'busy', started: '2026-12-13T10:00:00Z', updated: aTime),
          sess('b', status: 'busy', started: '2026-12-13T11:00:00Z', updated: bTime),
          sess('r1', updated: '2026-12-13T12:00:00Z'),
          sess('r2', updated: '2026-12-13T13:00:00Z'),
          sess('ask', status: 'waiting_input', updated: '2026-12-13T08:00:00Z'),
        ]..sort(runningOrder);
    for (final l in [at('2026-12-13T14:00:00Z', '2026-12-13T14:00:05Z'), at('2026-12-13T14:00:09Z', '2026-12-13T14:00:05Z')]) {
      final groups = runningGroups(l);
      expect([for (final g in groups) g.$1], ['Needs you', 'Working', 'Ready']);
      expect(ids(groups[0].$2), ['ask']);
      // By start, the later one first, whichever wrote last.
      expect(ids(groups[1].$2), ['b', 'a']);
      expect(ids(groups[2].$2), ['r2', 'r1']);
    }
  });

  test('a session parked on background commands is listed under Ready', () {
    final parked = Session.fromJson({'key': 'claude:p', 'id': 'p', 'provider': 'claude', 'status': 'idle', 'running': true, 'shells': 2, 'updated_at': '2026-12-13T12:00:00Z'});
    final groups = runningGroups([parked, sess('w', status: 'busy', updated: '2026-12-13T12:00:00Z')]);
    expect([for (final g in groups) g.$1], ['Working', 'Ready']);
    expect(ids(groups[1].$2), ['p']);
  });

  test('a group with nothing in it is left out', () {
    final groups = runningGroups([sess('r', updated: '2026-12-13T12:00:00Z')]);
    expect([for (final g in groups) g.$1], ['Ready']);
  });
}
