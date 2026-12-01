using System.Collections.Generic;

namespace Acme.Users
{
    public interface IUserRepository
    {
        void Save(User user);
        User Find(string name);
    }

    public class MemoryUserRepository : IUserRepository
    {
        private readonly Dictionary<string, User> store = new Dictionary<string, User>();

        public void Save(User user) => store[user.Name] = user;

        public User Find(string name)
        {
            return store.TryGetValue(name, out var user) ? user : null;
        }
    }
}
