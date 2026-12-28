export const Messages = {
  title: 'MongoDB Explorer',
  description:
    'Discover and query OpenEverest-managed MongoDB instances. Select an instance below to browse databases, view collections, and run find queries.',
  loading: 'Loading MongoDB instances…',
  unavailable: 'Some instances may be missing. Failed to list:',
  retry: 'Retry',
  empty:
    'No OpenEverest MongoDB instances are available. Deploy a MongoDB instance or ask your administrator for access.',
  columns: {
    name: 'Name',
    namespace: 'Namespace',
    k8sCluster: 'K8s Cluster',
    action: 'Action',
  },
  explore: 'Explore',
};
