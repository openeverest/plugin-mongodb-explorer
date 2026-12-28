const shop = db.getSiblingDB('shop');
shop.dropDatabase();
shop.orders.insertMany([
  { _id: 1, city: 'Oslo', qty: 1, pos: { x: 1, b: 1, a: 1, k: 1 }, tags: ['a', 'b', 'c'] },
  { _id: 2, city: 'Oslo', qty: 3, pos: { a: 1, b: 1, k: 1, x: 1 }, tags: ['a', 'b', 'c'] },
  { _id: 3, city: 'Bergen', qty: 2, tags: ['a', 'b', 'c'] },
]);
shop.counters.insertOne({ _id: 1, n: Long('9007199254740993') });
shop.big.insertMany([1, 2, 3].map((_id) => ({ _id, text: 'x'.repeat(4000000) })));
