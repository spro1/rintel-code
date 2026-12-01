using System;
using System.Collections.Generic;
using Acme.Users;

namespace Acme.Orders;

[ApiController]
[Route("orders")]
public class OrderController
{
    private readonly UserService users;

    public OrderController(UserService users)
    {
        this.users = users;
    }

    [HttpPost("place")]
    public string Place(string name, List<string> items)
    {
        var user = users.Create(name);
        int total = 0;
        foreach (var item in items)
        {
            if (string.IsNullOrEmpty(item)) continue;
            total += Price(item);
        }
        try
        {
            Audit.Log(user.Name, total);
        }
        catch (InvalidOperationException e)
        {
            Console.WriteLine(e.Message);
        }
        finally
        {
            total += 0;
        }
        switch (total)
        {
            case 0:
                return "empty";
            case > 100:
                return "big order for " + user.Name;
            default:
                return Describe(total);
        }
    }

    private int Price(string item) => item.Length * 10;

    private static string Describe(int total) => total switch
    {
        1 => "one",
        _ => "total " + total,
    };
}

public static class Audit
{
    public static void Log(string who, int amount)
    {
        if (amount > 0 && who != null) Console.WriteLine(who);
    }
}
