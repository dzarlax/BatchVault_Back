# BatchVault Backend API Documentation

## Overview

BatchVault Backend API is a RESTful API for managing recipes, ingredients, products, orders, clients, pricing, and dashboard workflows for small food production.

**Base URL:** `http://localhost:8080`

**Swagger UI:** `http://localhost:8080/swagger/index.html`

## Authentication

The API uses JWT (JSON Web Token) for authentication. After successful login, you will receive a token that must be included in the `Authorization` header for all protected endpoints.

**Header format:** `Authorization: Bearer <your_jwt_token>`

Protected routes also resolve workspace context. Clients may send `X-Workspace-ID: <workspace_id>`. Missing or blank `X-Workspace-ID` falls back to the user's default personal workspace. Malformed, zero, or inaccessible workspace IDs are rejected.

Prices are scoped by the resolved workspace. `user_id` on price responses remains the creating user/audit field during the workspace migration.

**Token expiration:** 24 hours

Orders include a business `date` field. When clients omit it on create, the backend falls back to the order creation time. Existing orders are backfilled from `created_at`.

---

## API Endpoints

### 🔐 Authentication

### Workspaces

#### GET `/api/workspaces`
Returns workspaces available to the authenticated user.

**Headers:**
- `Authorization: Bearer <your_jwt_token>`

**Response:**
```json
[
  {
    "id": 1,
    "name": "Personal workspace",
    "slug": "personal-1",
    "role": "owner"
  }
]
```

#### GET `/api/workspaces/current`
Returns the workspace resolved for the current request.

**Headers:**
- `Authorization: Bearer <your_jwt_token>`
- `X-Workspace-ID: 1` optional

**Response:**
```json
{
  "id": 1,
  "name": "Personal workspace",
  "slug": "personal-1",
  "role": "owner"
}
```

#### POST `/api/auth/register`
Регистрация нового пользователя.

**Request Body:**
```json
{
  "username": "string",
  "password": "string"
}
```

**Response (201):**
```json
{
  "id": 1,
  "username": "test_user",
  "created_at": "2024-01-01T00:00:00Z",
  "updated_at": "2024-01-01T00:00:00Z"
}
```

**Errors:**
- `400` - Пользователь уже существует
- `400` - Неверные данные запроса

---

#### POST `/api/auth/login`
Authenticate user.

**Request Body:**
```json
{
  "username": "string",
  "password": "string"
}
```

**Response (200):**
```json
{
  "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...",
  "expires_at": "2026-01-18T14:30:00Z"
}
```

**Errors:**
- `401` - Invalid credentials
- `400` - Invalid request data
- `429` - Rate limit exceeded (max 10 requests per minute for auth endpoints)

---

### 🍳 Recipes

#### GET `/api/recipes`
Получение списка рецептов пользователя.

**Query Parameters:**
- `recipe_id` (optional) - Фильтрация по ID рецепта
- `ingredient_id` (optional) - Фильтрация по ID ингредиента

**Response (200):**
```json
[
  {
    "id": 1,
    "name": "Beef Jerky Original",
    "user_id": 1,
    "total_cost": 250.50,
    "recipe_ingredients": [
      {
        "id": 1,
        "recipe_id": 1,
        "ingredient_id": 1,
        "quantity": 1000,
        "unit": "g",
        "calculated_cost": 180.00,
        "ingredient": {
          "id": 1,
          "name": "Говядина",
          "type": "Мясо",
          "prices": [
            {
              "id": 1,
              "price": 450.00,
              "quantity": 1,
              "unit": "kg",
              "date": "2024-01-01T00:00:00Z"
            }
          ]
        }
      }
    ],
    "created_at": "2024-01-01T00:00:00Z",
    "updated_at": "2024-01-01T00:00:00Z"
  }
]
```

---

#### GET `/api/recipes/{id}`
Получение рецепта по ID.

**Path Parameters:**
- `id` - ID рецепта

**Response (200):** Аналогично GET `/api/recipes`, но один объект

**Errors:**
- `404` - Рецепт не найден
- `400` - Неверный ID рецепта

---

#### POST `/api/recipes`
Создание нового рецепта.

**Request Body:**
```json
{
  "name": "New Recipe Name"
}
```

**Response (201):**
```json
{
  "id": 2,
  "name": "New Recipe Name",
  "user_id": 1,
  "created_at": "2024-01-01T00:00:00Z",
  "updated_at": "2024-01-01T00:00:00Z"
}
```

---

#### DELETE `/api/recipes/{id}`
Удаление рецепта.

**Path Parameters:**
- `id` - ID рецепта

**Response (200):**
```json
{
  "message": "Recipe deleted successfully"
}
```

**Errors:**
- `404` - Рецепт не найден

---

### 🥗 Ingredients

#### GET `/api/ingredients`
Получение списка ингредиентов.

**Response (200):**
```json
[
  {
    "id": 1,
    "name": "Говядина",
    "type": "Мясо",
    "created_at": "2024-01-01T00:00:00Z",
    "updated_at": "2024-01-01T00:00:00Z"
  }
]
```

---

#### POST `/api/ingredients`
Создание нового ингредиента.

**Request Body:**
```json
{
  "name": "Новый ингредиент",
  "type": "Тип ингредиента"
}
```

**Response (201):**
```json
{
  "id": 2,
  "name": "Новый ингредиент",
  "type": "Тип ингредиента",
  "created_at": "2024-01-01T00:00:00Z",
  "updated_at": "2024-01-01T00:00:00Z"
}
```

**Errors:**
- `400` - Ингредиент с таким именем уже существует

---

#### GET `/api/ingredients/check`
Проверка существования ингредиента по имени.

**Query Parameters:**
- `name` (required) - Имя ингредиента для проверки

**Response (200):**
```json
{
  "exists": true,
  "ingredient": {
    "id": 1,
    "name": "Говядина",
    "type": "Мясо"
  }
}
```

или

```json
{
  "exists": false
}
```

---

### 🔗 Recipe Ingredients

#### POST `/api/recipes/{id}/ingredients`
Add one ingredient to a recipe in the active workspace. Send a positive decimal
string with digits on both sides of any decimal separator. A comma or point is
accepted. The stored value uses a point and preserves fractional digits.
Invalid input returns 400 before any ingredient link is created. Membership and
the recipe line commit together. Strict mode requires an active membership.

A recipe allows one active line per ingredient, regardless of unit. A repeated
addition returns 409 with code `duplicate_recipe_ingredient`. Refresh the
recipe to inspect the existing line before taking further action.

**Path Parameters:**
- `id` - ID рецепта

**Request Body:**
```json
{
  "ingredient_id": 1,
  "quantity": "1.5",
  "unit": "g"
}
```

**Response (201):**
```json
{
  "id": 1,
  "recipe_id": 1,
  "ingredient_id": 1,
  "quantity": "1.5",
  "unit": "g",
  "created_at": "2024-01-01T00:00:00Z"
}
```

---

#### DELETE `/api/recipes/{id}/ingredients/{ingredient_id}`
Soft-delete the active ingredient line. Re-adding it is allowed. If multiple
legacy lines match, the API returns 409 with code `duplicate_recipe_ingredient`
and leaves all rows intact.

**Path Parameters:**
- `id` - ID рецепта
- `ingredient_id` - ID ингредиента

**Response (200):**
```json
{
  "message": "Ingredient deleted from recipe successfully"
}
```

---

### 📦 Products

#### GET `/api/products`
Получение списка продуктов пользователя.

**Response (200):**
```json
[
  {
    "id": 1,
    "name": "Beef Jerky Original",
    "description": "Classic beef jerky",
    "price": 300.00,
    "cost": 180.00,
    "image": "beef_jerky.jpg",
    "package_id": 1,
    "user_id": 1,
    "package": {
      "id": 1,
      "name": "Стандартная упаковка",
      "user_id": 1,
      "created_at": "2024-01-01T00:00:00Z",
      "updated_at": "2024-01-01T00:00:00Z"
    },
    "options": [
      {
        "id": 1,
        "product_id": 1,
        "recipe_id": 1,
        "user_id": 1,
        "created_at": "2024-01-01T00:00:00Z"
      }
    ],
    "created_at": "2024-01-01T00:00:00Z",
    "updated_at": "2024-01-01T00:00:00Z"
  }
]
```

---

#### GET `/api/products/{id}`
Получение продукта по ID.

**Path Parameters:**
- `id` - ID продукта

**Response (200):** Аналогично GET `/api/products`, но один объект

**Errors:**
- `404` - Продукт не найден
- `400` - Неверный ID продукта

---

#### POST `/api/products`
Создание нового продукта.

**Request Body:**
```json
{
  "name": "New Product",
  "description": "Product description"
}
```

**Response (201):**
```json
{
  "id": 2,
  "name": "New Product",
  "description": "Product description",
  "user_id": 1,
  "created_at": "2024-01-01T00:00:00Z",
  "updated_at": "2024-01-01T00:00:00Z"
}
```

---

#### PUT `/api/products/{id}`
Обновление продукта.

**Path Parameters:**
- `id` - ID продукта

**Request Body:**
```json
{
  "name": "Updated Product",
  "description": "Updated description"
}
```

**Response (200):**
```json
{
  "id": 1,
  "name": "Updated Product",
  "description": "Updated description",
  "user_id": 1,
  "updated_at": "2024-01-01T00:00:00Z"
}
```

---

#### DELETE `/api/products/{id}`
Удаление продукта.

**Path Parameters:**
- `id` - ID продукта

**Response (200):**
```json
{
  "message": "Product deleted successfully"
}
```

---

### 💰 Prices

#### GET `/api/prices`
Получение списка цен на ингредиенты.

Returns prices for the resolved workspace. Use `X-Workspace-ID` to select a workspace, or omit it to use the default personal workspace.
Price `quantity` is a JSON number and may be decimal, for example `2.5`.

**Query Parameters:**
- `ingredient_id` (optional) - Фильтрация по ID ингредиента

**Response (200):**
```json
[
  {
    "id": 1,
    "ingredient_id": 1,
    "price": 450.00,
    "quantity": 2.5,
    "unit": "kg",
    "date": "2024-01-01T00:00:00Z",
    "user_id": 1,
    "workspace_id": 1,
    "ingredient": {
      "id": 1,
      "name": "Говядина",
      "type": "Мясо"
    }
  }
]
```

---

#### POST `/api/prices`
Добавление новой цены для ингредиента.

Creates a price in the resolved workspace. The request body does not accept `workspace_id`; it is taken from `X-Workspace-ID` or the default personal workspace.
Price `quantity` must be greater than zero and may be decimal.

**Request Body:**
```json
{
  "ingredient_id": 1,
  "price": 500.00,
  "quantity": 2.5,
  "unit": "kg",
  "date": "2024-01-01T00:00:00Z"
}
```

**Response (201):**
```json
{
  "id": 2,
  "ingredient_id": 1,
  "price": 500.00,
  "quantity": 2.5,
  "unit": "kg",
  "date": "2024-01-01T00:00:00Z",
  "user_id": 1,
  "workspace_id": 1
}
```

---

### 👥 Clients

#### GET `/api/clients`
Получение списка клиентов.

**Response (200):**
```json
[
  {
    "id": 1,
    "name": "Иван Иванов",
    "email": "ivan@example.com",
    "phone": "+7-999-123-45-67",
    "address": "Москва, ул. Примерная, 1",
    "user_id": 1,
    "created_at": "2024-01-01T00:00:00Z",
    "updated_at": "2024-01-01T00:00:00Z"
  }
]
```

---

#### GET `/api/clients/{id}`
Получение клиента по ID.

**Path Parameters:**
- `id` - ID клиента

**Response (200):** Аналогично GET `/api/clients`, но один объект

---

#### POST `/api/clients`
Создание нового клиента.

**Request Body:**
```json
{
  "name": "Новый Клиент",
  "email": "client@example.com",
  "phone": "+7-999-000-00-00",
  "address": "Адрес клиента"
}
```

**Response (201):**
```json
{
  "id": 2,
  "name": "Новый Клиент",
  "email": "client@example.com",
  "phone": "+7-999-000-00-00",
  "address": "Адрес клиента",
  "user_id": 1,
  "created_at": "2024-01-01T00:00:00Z"
}
```

---

#### PUT `/api/clients/{id}`
Обновление клиента.

**Path Parameters:**
- `id` - ID клиента

**Request Body:**
```json
{
  "name": "Обновленное имя",
  "email": "updated@example.com",
  "phone": "+7-999-111-11-11",
  "address": "Новый адрес"
}
```

**Response (200):** Обновленный объект клиента

---

#### DELETE `/api/clients/{id}`
Удаление клиента.

**Path Parameters:**
- `id` - ID клиента

**Response (200):**
```json
{
  "message": "Client deleted successfully"
}
```

---

### 📋 Orders

#### GET `/api/orders`
List orders by descending order date, then creation time. Both list and detail
include `client_archived`. A true value confirms that the original customer
belongs to this workspace and has been archived. The reference remains in
`client_id`. No archived contact details are loaded. Treat an empty nested
client without an archive marker as unresolved until an active match is found.

**Response (200):**
```json
[
  {
    "id": 1,
    "client_id": 1,
    "client_archived": false,
    "status": "new",
    "comment": "Особые пожелания клиента по доставке",
    "user_id": 1,
    "client": {
      "id": 1,
      "name": "Иван Иванов",
      "email": "ivan@example.com",
      "phone": "+7-999-123-45-67",
      "address": "Москва, ул. Примерная, 1"
    },
    "items": [
      {
        "id": 1,
        "order_id": 1,
        "product_id": 1,
        "quantity": 5,
        "price": 300.00,
        "cost_price": 180.00,
        "product": {
          "id": 1,
          "name": "Beef Jerky Original",
          "description": "Classic beef jerky",
          "price": 300.00,
          "cost": 180.00,
          "package": {
            "id": 1,
            "name": "Стандартная упаковка"
          }
        }
      }
    ],
    "created_at": "2024-01-01T00:00:00Z",
    "updated_at": "2024-01-01T00:00:00Z"
  }
]
```

---

#### GET `/api/orders/{id}`
Получение заказа по ID.

**Path Parameters:**
- `id` - ID заказа

**Response (200):** Аналогично GET `/api/orders`, но один объект

---

#### POST `/api/orders`
Select an active customer in this workspace. Every item on POST and full PUT
must include a finite, non-negative JSON number in `price`. Explicit zero is a
free sale. Missing, null, quoted, negative and out-of-range prices return 400
and reject the entire order. Manual cost may be zero independently of sale price.

**Request Body:**
```json
{
  "client_id": 1,
  "status": "new",
  "comment": "Особые пожелания клиента по доставке",
  "items": [
    {
      "product_id": 1,
      "quantity": 5,
      "price": 300.00,
      "cost_price": 180.00
    },
    {
      "product_id": 2,
      "quantity": 3,
      "price": 250.00
    }
  ]
}
```

**Примечания:**
- `cost_price` - необязательное поле. Если не указано, автоматически используется себестоимость из продукта
- `status` - необязательное поле. По умолчанию устанавливается "new"
- `comment` - необязательное поле. Комментарий к заказу
- Возможные статусы заказа: "new", "in_progress", "ready", "finished", "canceled"

**Response (201):**
```json
{
  "id": 1,
  "client_id": 1,
  "status": "new",
  "comment": "Особые пожелания клиента по доставке",
  "user_id": 1,
  "client": {
    "id": 1,
    "name": "Иван Иванов",
    "email": "ivan@example.com",
    "phone": "+7-999-123-45-67",
    "address": "Москва, ул. Примерная, 1"
  },
  "items": [
    {
      "id": 1,
      "order_id": 1,
      "product_id": 1,
      "quantity": 5,
      "price": 300.00,
      "cost_price": 180.00,
      "product": {
        "id": 1,
        "name": "Beef Jerky Original",
        "description": "Classic beef jerky",
        "price": 300.00,
        "cost": 180.00,
        "package": {
          "id": 1,
          "name": "Стандартная упаковка"
        }
      }
    },
    {
      "id": 2,
      "order_id": 1,
      "product_id": 2,
      "quantity": 3,
      "price": 250.00,
      "cost_price": 150.00,
      "product": {
        "id": 2,
        "name": "Beef Jerky Spicy",
        "description": "Spicy beef jerky",
        "price": 250.00,
        "cost": 150.00
      }
    }
  ],
  "created_at": "2024-01-01T00:00:00Z",
  "updated_at": "2024-01-01T00:00:00Z"
}
```

**Errors:**
- `400` - Неверные данные запроса
- `400` - Клиент не найден или не принадлежит пользователю
- `400` - Продукт не найден или не принадлежит пользователю

---

#### PUT `/api/orders/{id}`
Full edits can retain the same archived client. The server verifies the stored
reference against the locked order and its workspace. A new selection must be
active in that workspace. Missing or invalid references return 400. The
status-only endpoint does not require customer or item fields.

**Path Parameters:**
- `id` - ID заказа

**Request Body:** Аналогично POST `/api/orders` (включая поле `comment`)

**Response (200)** — `{"message":"Order updated successfully"}`. Fetch the order again to read its saved rows. If that read fails, retry only the GET.

---

#### PUT `/api/orders/{id}/status`
Обновление статуса заказа.

**Path Parameters:**
- `id` - ID заказа

**Request Body:**
```json
{
  "status": "ready"
}
```

**Response (200):**
```json
{
  "message": "Order status updated successfully"
}
```

---

#### DELETE `/api/orders/{id}`
Удаление заказа.

**Path Parameters:**
- `id` - ID заказа

**Response (200):**
```json
{
  "message": "Order deleted successfully"
}
```

---

### 📦 Packages

#### GET `/api/packages`
Получение списка упаковок.

**Response (200):**
```json
[
  {
    "id": 1,
    "name": "Стандартная упаковка",
    "weight": 100,
    "price": 50.00,
    "user_id": 1,
    "created_at": "2024-01-01T00:00:00Z"
  }
]
```

---

#### POST `/api/packages`
Создание новой упаковки.

**Request Body:**
```json
{
  "name": "Новая упаковка",
  "weight": 150,
  "price": 75.00
}
```

**Response (201):** Созданный объект упаковки

---

### 📊 Dashboard

#### GET `/api/dashboard`
Returns statistics for the active workspace. Successful responses always include
`recent_orders` and `order_type_distribution` as arrays, including `[]` when
there are no orders. Recipe and product counts are independent of order history.
`pending_orders` includes `new`, `in_progress` and `ready` orders. The five most
recent orders can have any status.

**Response (200):**
```json
{
  "total_recipes": 15,
  "total_products": 8,
  "total_orders": 42,
  "pending_orders": 6,
  "recent_orders": [
    {
      "id": 1,
      "client_name": "Иван Иванов",
      "total_amount": 1500.00,
      "status": "new",
      "order_date": "2024-01-01T00:00:00Z"
    }
  ],
  "order_type_distribution": [
    {
      "type": "new",
      "count": 3
    },
    {
      "type": "in_progress",
      "count": 2
    },
    {
      "type": "ready",
      "count": 1
    },
    {
      "type": "finished",
      "count": 35
    },
    {
      "type": "canceled",
      "count": 1
    }
  ]
}
```

**Описание полей:**
- `total_recipes` - общее количество рецептов пользователя
- `total_products` - общее количество продуктов пользователя
- `total_orders` - общее количество заказов пользователя
- `pending_orders` - количество незавершенных заказов (не "finished" и не "canceled")
- `recent_orders` - список последних 5 заказов с рассчитанной суммой
- `order_type_distribution` - распределение заказов по статусам

---

### 👤 Profile

#### POST `/api/profile/change-password`
Изменение пароля пользователя.

**Request Body:**
```json
{
  "current_password": "current_password",
  "new_password": "new_password"
}
```

**Response (200):**
```json
{
  "message": "Password changed successfully"
}
```

**Errors:**
- `400` - Неверный текущий пароль
- `400` - Неверные данные запроса

---

## Error Responses

All errors are returned in the following format:

```json
{
  "error": "Error description"
}
```

### Common Error Codes:
- `400` - Bad Request (invalid request data)
- `401` - Unauthorized (authentication required)
- `403` - Forbidden (insufficient permissions)
- `404` - Not Found (resource not found)
- `429` - Too Many Requests (rate limit exceeded)
- `500` - Internal Server Error (server error)

---

## Rate Limiting

The API implements rate limiting to prevent abuse:

- **Global limit:** 60 requests per minute per user/IP
- **Authentication endpoints:** 10 requests per minute per IP
- **Headers:** Responses include `X-RateLimit-Limit` header

**Rate Limit Response (429):**
```json
{
  "error": "Rate limit exceeded: maximum 60 requests per minute"
}
```

---

## Input Validation

The API validates all input data:

**Orders:**
- `quantity` must be greater than 0
- `price` is required and may be zero
- `cost_price` cannot be negative
- At least one item is required

**Products:**
- `name` is required (min 1 character)
- `price` is required and cannot be negative
- `cost` cannot be negative
- `package_id` is required

**Clients:**
- `name` is required (min 1 character)
- `surname` is required (min 1 character)

**Recipes, Ingredients, Packages:**
- `name` is required (min 1 character)

---

## Data Models

### User
```json
{
  "id": "uint",
  "username": "string",
  "password": "string (hashed)",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

### Recipe
```json
{
  "id": "uint",
  "name": "string",
  "user_id": "uint",
  "total_cost": "float64 (calculated)",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

### Ingredient
```json
{
  "id": "uint",
  "name": "string (unique)",
  "type": "string",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

### Price
```json
{
  "id": "uint",
  "ingredient_id": "uint",
  "price": "float64",
  "quantity": "float64",
  "unit": "string",
  "date": "timestamp",
  "user_id": "uint"
}
```

### Client
```json
{
  "id": "uint",
  "name": "string",
  "email": "string",
  "phone": "string",
  "address": "string",
  "user_id": "uint",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

### Product
```json
{
  "id": "uint",
  "name": "string",
  "description": "string",
  "price": "float64",
  "cost": "float64",
  "image": "string",
  "package_id": "uint",
  "user_id": "uint",
  "package": "Package object",
  "options": "ProductOption array",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

### Package
```json
{
  "id": "uint",
  "name": "string",
  "user_id": "uint",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

### ProductOption
```json
{
  "id": "uint",
  "product_id": "uint",
  "recipe_id": "uint",
  "user_id": "uint",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

### Order
```json
{
  "id": "uint",
  "client_id": "uint",
  "status": "string (new|in_progress|ready|finished|canceled)",
  "comment": "string",
  "total_amount": "float64",
  "order_date": "timestamp",
  "delivery_date": "timestamp",
  "user_id": "uint",
  "created_at": "timestamp",
  "updated_at": "timestamp"
}
```

---

#### GET `/api/dashboard/profit`
Returns totals for finished orders with active order items in the active workspace.
A successful response with no matching items has zero totals and a zero count.
Profit per order is undefined when the count is zero. Treat an unsuccessful
request as unavailable and retry the read independently.

**Response (200):**
```json
{
  "total_revenue": 15000.00,
  "total_costs": 9000.00,
  "total_profit": 6000.00,
  "order_count": 25
}
```

**Описание полей:**
- `total_revenue` - общая выручка от завершенных заказов
- `total_costs` - общая себестоимость завершенных заказов  
- `total_profit` - чистая прибыль (выручка - себестоимость)
- `order_count` - количество завершенных заказов

**Notes:**
- Calculation is performed only for orders with status "finished"
- Revenue: `SUM(price * quantity)` for all items in finished orders
- Cost: `SUM(cost_price * quantity)` for all items in finished orders

---

## Notes

1. **Authentication**: All endpoints except `/api/auth/*` require JWT token
2. **User Filtering**: All data is automatically filtered by current user ID
3. **Cost Calculation**: Recipe costs are calculated automatically based on latest ingredient prices
4. **Ingredient Uniqueness**: System prevents creation of duplicate ingredients
5. **Soft Delete**: Models use soft delete (records are marked as deleted but not physically removed)
6. **Rate Limiting**: API enforces rate limits to prevent abuse (60 req/min globally, 10 req/min for auth)
7. **Input Validation**: All inputs are validated for data integrity (positive quantities, non-negative prices, required fields)
8. **JWT Expiration**: Tokens expire after 24 hours for enhanced security
9. **Index Optimization**: Database indexes are automatically created for optimal query performance 

## Product cost calculation

All costing reads and writes use the resolved workspace. Existing products stay in `manual` mode; legacy `cost` values and saved order costs are preserved. The new metadata is additive. Updated clients must use `cost_estimate` for calculated products and must never treat a legacy `cost` value as a fallback for an incomplete calculation.

### Recipe and package inputs

- `POST /api/recipes` accepts optional `planned_yield_g`; `PATCH /api/recipes/{id}` updates only this field. It is the finished content weight for the recipe's listed ingredient quantities, after processing. A positive decimal with at most three fractional digits is required; `null` clears it, omission preserves it on PATCH.
- `POST /api/packages` accepts optional `net_weight_g` and `unit_cost`; `PATCH /api/packages/{id}` changes these fields and/or `name`. Net weight is positive with at most three fractional digits. Unit cost is nonnegative with at most two fractional digits. `null` means unknown; an explicit zero unit cost means free packaging. Names are never parsed for weight or cost.
- First-time initialization of a used package's unknown weight requires `confirm_weight_initialization: true` after reviewing linked products. An existing assortment that does not match the proposed weight returns 409. Once a used package has a weight, create another format to change it. Unused formats remain editable. Changing unit cost affects current estimates, never saved order costs.
- Ingredient price creation requires an explicit non-null `price`, including zero, and a finite positive purchased `quantity`. Latest prices are selected within the workspace by date, creation timestamp and ID, descending.

### Product configuration and preview

`POST /api/products` and `PUT /api/products/{id}` accept:

```json
{
  "name": "Five flavours, 250 g",
  "price": 1200,
  "package_id": 12,
  "cost_mode": "assortment",
  "cost_recipe_id": null,
  "components": [
    {"recipe_id": 1, "quantity_g": 50},
    {"recipe_id": 2, "quantity_g": 50},
    {"recipe_id": 3, "quantity_g": 50},
    {"recipe_id": 4, "quantity_g": 50},
    {"recipe_id": 5, "quantity_g": 50}
  ]
}
```

`manual` uses the complete legacy `cost`, with no additional packaging. `recipe` requires exactly one `cost_recipe_id` and no components. `assortment` requires at least two distinct component recipes and positive gram amounts, with no `cost_recipe_id`. Component grams must equal the known package net weight exactly. Existing `recipe_ids` links remain independent and never select a costing mode automatically. Omitted costing configuration is preserved on update. Entering `cost` on a calculated product returns 409 unless the request explicitly switches to `manual`.

`POST /api/products/cost-preview` accepts the same costing fields plus `package_id` (and `cost` for manual preview), without a name/price. It returns a `CostEstimate` and writes no rows or notifications. Malformed composition or foreign references return 400. Structurally valid configurations with missing yield/price/package metadata can be saved and return an incomplete estimate.

The ordinary formula is `ingredient batch cost / planned_yield_g * package net_weight_g + package unit_cost`. Assortments sum each recipe's per-gram rate times its assigned grams, then add exactly one final package. There are no inner packages, alternative recipes or nested sets. Recognized `packaging` ingredients in a costing recipe make it incomplete so packaging is not charged twice. They remain in the legacy ingredient subtotal.

Calculations use base-ten rational arithmetic, preserve unrounded component amounts internally and round the final sale-unit total once, to two fractional digits, half away from zero. New weight columns are `numeric(14,3)`, packaging cost is `numeric(14,2)`; calculated totals are bounded to the latter monetary range. Other legacy money columns are unchanged.

Product list/detail responses include `cost_estimate` with `status`, `source`, nullable `total_cost`, `content_cost`, `packaging_cost`, recipe components, input price references, issues and a calculation timestamp. `complete` with `total_cost: 0` is valid. `incomplete` has `total_cost: null`; clients show issues and suppress profit/margin. Recipe responses also include planned yield, per-gram cost and ingredient `cost_status`; legacy `total_cost` remains a potentially partial ingredient subtotal. These estimates cover ingredients and packaging only.

### Orders and historical costs

For every new/replaced calculated order item the server recomputes the current estimate in the write transaction. Updated clients submit their displayed two-decimal `cost_price` as an assertion. A different rounded amount or incomplete calculation returns 409 and rolls back the entire write. Clients refresh and explicitly review the new amount. Legacy omission accepts the current cost at save time. Manual items permit an explicit nonnegative cost override, including zero.

The server persists `cost_price` and a versioned JSON `cost_snapshot` containing source, amount, estimate/input references and timestamp. Clients send stable order item `id` values on PUT. Unchanged saved rows retain their cost and snapshot across quantity/status/price edits, product source changes and product deletion. Calculated historical cost cannot be overridden. Legacy rows with no snapshot remain historical manual rows; explicit edits create manual provenance. Unique ID-less legacy matches remain supported, but ambiguous calculated matches return 409. Unknown snapshot versions/sources are rejected on edit.

POST returns the saved order. PUT retains its success-message response; clients then GET `/api/orders/{id}` to obtain authoritative saved rows/snapshots. After a successful PUT, a failed GET is recovered by retrying only the read, never the write. Historical order totals and profit always use saved item costs, never live estimates.

### Local verification

Focused costing suites run with `go test ./controllers ./services`. The PostgreSQL migration/JSONB/decimal test is opt-in with `COSTING_TEST_DATABASE_URL` and accepts only a local database named `costing_test`; it uses and drops its own unique schema. No production data is required. Schema changes are additive and migration can run repeatedly. Rollback requires retaining these fields and snapshots; do not drop them or operate calculated products through older clients that ignore `cost_mode`.


### Package concurrency and costing regression tests

Package PATCH uses PostgreSQL READ COMMITTED while holding the same package row lock acquired by product writers. Its usage/composition checks run after acquiring that lock and therefore see newly committed product links. Product/order costing and previews retain repeatable-read graph consistency. An established weight change, unreviewed initialization or mismatching assortment must return 409 even when a product is committed while PATCH waits.

The opt-in controller test `TestPackageMutationObservesProductCommittedWhileWaiting` uses actual concurrent handlers, an insert barrier and an observed PostgreSQL lock wait. Set `COSTING_TEST_DATABASE_URL` to an isolated local database named `costing_test` and run `go test ./controllers ./database -run 'PackageMutation|ProductCostingPostgres' -count=1`. The fixtures create and drop unique schemas; no production database is accepted.

Web `npm run test:costing` checks the shared network quote-refresh operation. `npm run test:costing:browser` is opt-in against synthetic localhost fixtures and verifies both order surfaces through 409, refresh and save. iOS `OrderCostReviewTests` covers quote fetches, historical selection restoration, price retention and late-response rejection. Android `OrdersViewModelRecoveryTest` covers per-order pending reads and editor navigation after successful PUT/failed GET.

Product type configuration can be disabled with `PRODUCT_TYPES_V1_ENABLED=false`.
Workspace responses expose `capabilities.product_types_v1`; existing product
reads remain available while new product type configuration writes are disabled.

Product writes using `product_types_v1` specify `product_type` (`standard` or
`assortment`) and an update `configuration_version`. `recipe_id` and
`cost_recipe_id` are nullable aliases for a standard product's primary recipe;
if both are supplied they must agree. Product-based assortments use
`composition_basis: "products"` and `assortment_components` entries with
`component_product_id`, `quantity_g`, and `position`. Recipe-based legacy
assortments use `composition_basis: "legacy_recipes"` and `components`.
Conversion requires explicit product entries. A manual cost is the whole unit
cost including packaging; automatic costing uses component recipe rates and
adds the assortment package once. Missing inputs leave automatic total cost
null. A 409 requires refreshing configuration or using a current client. A
successful write with `refresh_required: true` is already committed; clients
should retry GET rather than resubmit it.

## Serbian receipt imports (v1)

The API uses Bearer authentication and requires an explicit `X-Workspace-ID`.
Enable with `RECEIPT_IMPORT_ENABLED=true`. Both comma-separated lists
`RECEIPT_IMPORT_USER_IDS` and `RECEIPT_IMPORT_WORKSPACE_IDS` are required. Missing or invalid IDs disable access. Only the authenticated owner of a selected personal workspace can import.
The workspace must use RSD and the user must have write access.
Leave the flag off until the client and server are ready.
Use a single process or sticky routing for drafts. A restart discards drafts.
Amounts ending in `_minor` are integer para. Source unit prices and previous
price totals are in RSD. Quantities are decimal strings on the import API.

All routes below are relative to `/api/receipt-imports`.

| Method and path | Contract |
| --- | --- |
| GET /capabilities | Returns enabled, version 1 and currency RSD. Hide import if disabled or absent. |
| POST /preview | Send verification_url from a Serbian fiscal QR in the JSON body. Returns preview_id, expires_at, merchant, fiscal_time, currency, total_minor and groups. An existing purchase returns only import_id. |
| POST /quote | Submit the selected groups as below. Response includes quote_id, expires_at, total_minor, excluded_minor and one price per ingredient. Each price reports its quantity, base unit, previous price if known and latest-price impact. A new quote replaces the preceding quote. |
| POST /confirm | Send quote_id with a unique Idempotency-Key header (8–128 characters). A new import returns 201 with import_id, merchant, fiscal_time, total_minor and prices with price_id. Reuse the exact key and quote after network loss for a 200 replay. |
| POST /cancel | Send preview_id to discard a draft. Returns 204. |
| GET /{id} | Read the selected share of a confirmed import within this workspace. |

Example quote for four kilograms from a five-kilogram line

```json
{
  "preview_id": "opaque-preview",
  "selections": [{
    "group_id": "1",
    "selected_quantity": "4",
    "ingredient_id": 42,
    "pack_size": "1",
    "pack_unit": "kg",
    "mapping_action": "save"
  }]
}
```

- Each group has id, name, code, unit, quantity, unit_price, total_minor and
  optional mapping. A mapping contains ingredient_id, pack_size, pack_unit
  and optional suggested. Require manual selection for suggested matches.
  Use keep for a one-off choice, save to remember a verified pack or forget
  to remove the rule on confirmation. Store identity includes seller tax ID,
  item identifiers, unit and normalized full label.
- Submit 1–100 distinct group IDs. Measured goods use their original unit
  with multiplier 1. For pieces or unknown units supply the confirmed content
  per source unit. Valid pack units are g, kg, ml, l and pcs. Piece counts are
  integral. Decimal inputs allow 12 integer and 9 fractional digits.
- Instead of an active ingredient_id the user may explicitly request
  `"new_ingredient":{"name":"Example flour","type":"base"}`. Disclose shared
  catalog visibility and potential linking/reactivation of an exact name
  with the same type. No catalog mutation occurs before confirmation.
- Group quantities consume original lines in order using discounted line
  totals and half-up rounding in para. Price rows aggregate the business share
  per ingredient in g, ml or pcs at fiscal time. A confirmed receipt cannot
  be extended. Previous order snapshots are unchanged.
- The 15-minute in-memory draft limit is eight per actor/workspace and 128
  per process. Never log QR payloads or store the household basket. Clients
  send only the verification URL to preview, never a photo.
- 202 pending requests may retry after 30 seconds. 409 duplicate includes
  import_id. Refresh on stale_quote, change the key only for a new operation,
  and rescan on 410 expired. Handle 422 for invalid_receipt or invalid_selection,
  429 for throttling, 503 for disabled/unavailable, and 401/403 for access
  changes. Journal-only or unreconciled layouts require manual price entry.

## Cooking stock selection

`POST /api/cooking/plan-preview` returns an optional `stock_options` array.
For example, `[{"lot_id":7,"max_quantity":"1.000"}]` permits up to one unit
of lot 7. Resolve its name and unit from `stock.lots`. Select a package with
`"stock_uses":[{"lot_id":7,"quantity":"1"}]` and preview again before saving.
Send an empty list to remove all selected sources when replanning.
See [Cooking v1](docs/cooking-v1.md) for matching rules, reason codes,
reservation semantics and concurrency checks.

## Actual packaging use

The catalog and cooking endpoints require the selected workspace and existing
authentication. The catalog requires cooking to be enabled. Viewers can read
the catalog and preview a packing. They cannot change defaults, prices or stock.

| Method | Path | Request or result |
|---|---|---|
| GET | `/api/packaging` | Workspace currency, active materials and per-product defaults |
| POST | `/api/packaging/materials` | Create with `name`, `currency`, nullable decimal-string `unit_cost` and `archived: false` |
| PUT | `/api/packaging/materials/:id` | Replace the same fields. Archiving removes links to this material from future defaults |
| PUT | `/api/packaging/defaults/:id` | Replace all rows for the product ID. An empty array clears defaults |

One unit of the example product uses five halves of a large bag.

```json
{"rows":[{"material_id":7,"half":true,"count":5}]}
```

Omit `packaging` on the first `POST /api/cooking-runs/:id/packing-preview`
to suggest counts from the catalog. To change the suggestion, preview again
with actual counts for the whole operation. Include each positive product
in the usage rows or explicitly in `unrecorded`. A piece can be filled or
spoiled. Use a separate row for each material and piece size per product.

```json
{
  "lines":[{"product_id":18,"quantity":1}],
  "packaging":{
    "rows":[{"product_id":18,"material_id":7,"half":true,"filled":5,"spoiled":1}],
    "unrecorded":[]
  }
}
```

For this example, a whole bag price of 12 RSD gives three bag equivalents
and an expense of 36 RSD. Return the confirmed rows, unrecorded IDs and
the opaque `packaging.quote` in `results.packing.packaging` or the top-level
`packaging` field of a subsequent `packings` request. The ordinary cooking
operation ID, run version and stock version are still required. A stale
price or invalidated material returns 409. Refresh the catalog and preview
before confirming. Omission on a legacy save records no packaging expense.

Run detail includes `packaging.sessions` linked to cooking operation IDs,
`filled`, `spoiled`, `complete` and `totals` keyed by currency. Totals cover
complete sessions only. Never present partial totals as a complete run cost.
See [cooking history](docs/cooking-v1.md) for accounting rules.

## Production profit v1 (local stage 3.4)

Only when workspace capabilities.production_profit_v1 is true (COOKING_ENABLED and PRODUCTION_PROFIT_ENABLED both true). URLs below follow /api. All amounts, rates, quantities and minutes are decimal strings. Missing optional inputs are omitted or null, never blank or coerced to zero. IDs and counts are numbers. Existing cooking errors and operation replay apply. Viewers cannot edit. No changes to the legacy profit endpoint.

* GET /cooking/cost-settings and PUT same body and response: {currency:string, hourly_rate?:string, energy?:string, kwh?:string, tariff?:string}. PUT replaces settings. Choose either flat energy or kwh and tariff. Incomplete settings allowed.
* POST /cooking-runs/:id/cost-preview body is the planned results or subsequent packings payload with optional top-level cost object and no operation_id required. Results use actual_usable_g and optional nested packing as usual, subsequent packing uses lines and packaging at top level. For ingredient suggestions before output weights are entered, POST {}. No cost inside nested packing. Cost object: {quote?:string, hourly_rate?:string, energy?:string, kwh?:string, tariff?:string, production_minutes?:string, packing_minutes?:string, product_minutes?:{[product_id]:string}, confirmed?:boolean, overrides?:[{key:string,amount?:string,quantity?:string}]}. A direct amount is the entire ingredient line, quantity in the suggested unit. Explicit product_minutes must cover all packed products and sum to packing_minutes. Otherwise allocate by filled pieces. Energy overrides replace workspace defaults. confirmed=true attests to actual ingredient quantities, source prices, minutes and measured energy after user review. Default energy without an explicit operation override remains rate-based.
* Response {currency,quote,coverage,ingredients:[{key,recipe_id,ingredient_id,name,unit,quantity,amount:string|null,price_id?:number,date?:string}],energy:string|null,production_labor:string|null,packing_labor:string|null,flavors:[{recipe_id,cost:string|null,per_100g:string|null}],products:[{product_id,packaging:string|null,packing_labor:string|null}],issues:string[]}. Cost per flavour includes production only. Product rows describe additional packing expenses. Preview again when inputs or packaging change. On save via existing results or packings send same top-level cost object including returned quote. Review updated quote explicitly after 409. Old requests without cost are accepted as incomplete.
* GET /orders/:id/profit returns {order_id,currency,coverage,earned:boolean,revenue,estimate,estimated_profit,discount:string|null,known_cost,cost:string|null,profit:string|null,before_labor:string|null,margin_percent:string|null,variance:string|null,ingredients,energy,production_labor,packaging,packing_labor,issues:string[],uncovered_units:number}. Coverage is measured, rate_based or incomplete. Breakdown is known amounts only. Variance is profit minus estimated_profit. A negative discount is a premium. Preview until finished, earned only when finished and complete.
* GET /dashboard/production-profit returns {currency,measured,rate_based,incomplete,combined,losses:string,unknown_losses:number,unmatched_issues:number}. Each bucket {count:number,revenue:string,cost:string|null,profit:string|null,before_labor:string|null}. Finished orders only. Combined includes measured and rate_based. Losses stay separate. Issue codes: missing_price, missing_energy, missing_time, missing_packaging, missing_source, uncovered_units, unmatched_issue, currency_mismatch. Unknown issues should retain a generic localized fallback.

Shared synthetic acceptance fixture (RSD). Output 900 g at 3 per gram. Order A revenue 2100, estimate 1650, estimated_profit 450, discount 300, ingredients 1320, energy 80, production_labor 400, packaging 60, packing_labor 60, cost 1920, profit 180, before_labor 640, variance -270. Order B revenue 1000, cost 830, profit 170. Combined revenue 3100, cost 2750, profit 350, before_labor 1026.67. Remaining 50 g carry 150. Use decimal strings. Round individual components by largest remainder.

### Energy and preparation details

Workspace settings optionally accept `devices` as an array of objects with
a nonblank name, positive integer count, positive watts and nonnegative
hours. Watts and hours are decimal strings. In device mode omit energy and
kwh on PUT. The response includes equipment and the estimated total kWh,
calculated as the sum of count × watts × hours divided by 1,000 and rounded
to four decimal places. A tariff is required to price that consumption.
Defaults are rate-based. To confirm measured usage supply an explicit
operation reading or amount. Editing defaults never rewrites a prior issue.

Run-scoped preparation preview accepts an optional cost input and returns
`cost_preview`. The preparation save accepts its reviewed quote as a draft.
An output requires a fresh review. Price suggestions use the run calendar
date, latest compatible purchase, creation time and ID as tie-breakers.
Overrides correct the cost basis without rewriting physical preparation.
New lines freeze the catalog reference in their cost snapshot when the
capability is enabled. Missing historical references leave discount null.

## Order workflow 3.5

All operations use the JWT workspace context. A sale price is the agreed
amount per sale unit. The server freezes the list price in the cost snapshot
and exposes it as optional `items[].reference_price`. Missing historical
references stay unknown. A zero sale is valid. Discount equals the sum of
(reference price minus sale price) times quantity. A negative discount is a
premium. Production profit uses the agreed revenue directly.

### POST /api/orders/line-preview

Submit `product_id` alone for the default portions, or include a proposed
per-unit configuration. Example for a 1 kg single-recipe product:

```json
{
  "product_id": 101,
  "configuration": {
    "version": 1,
    "portions": [{"recipe_id": 1, "grams": "200", "count": 5}],
    "note": "Pack separately"
  }
}
```

The response contains `configuration` with server-resolved recipe names,
numeric `reference_price` and `cost_price`, and an opaque `quote_token`.
The token is a stale-data check. The server independently validates the
request in the write transaction. Submit the reviewed configuration and
token on the order item. A default reset requires an existing item ID,
`reset_configuration: true`, no configuration and the default preview token.
Omission keeps an existing same-product configuration. A PUT may include
`expected_updated_at` from the loaded order for optimistic concurrency.
A stale order, stale quote, missing configured item identity or active
reservation conflict returns 409. Refresh and review before resubmission.
Invalid weights, foreign recipes and unsupported configurations return 400.

### Planning and profit

Confirm ready selections with `include_ready: true` on plan preview and
creation or replan. The optional `plan.shopping_list` contains ingredient_id,
name and quantity_g after stock. Check flavour issues for incomplete yields.
Use the opaque numeric `plan.products[].id` as product_id in all packing,
material and minute allocations. For custom variants, catalog_product_id
identifies the underlying product. Per-customer notes live on order_lines.
Stock lots retain the catalogue product_id and expose variant_id for variants.
Each production report bucket returns order_ids for drill-down. Combined
includes measured and rate-based orders. Incomplete results stay separate.

## Cooking progress

The workspace capability `cooking_progress_v1` advertises synchronization.
When `cooking_progress_starts` is false, existing journals can still be read,
edited and closed. Viewers can read only. Use the same bearer and workspace
headers as for the cooking run.

* GET /api/cooking-progress returns `{"items":[...]}` with active snapshots.
* GET /api/cooking-runs/:id/progress returns `{"revision":0}` before tracking.
  Otherwise it returns run_id, revision, updated_at, closed and journal.
* PUT /api/cooking-runs/:id/progress takes operation_id (UUID),
  expected_revision (integer starting at zero) and journal (complete snapshot).
  Success returns the saved snapshot. Retry the same request after a timeout.
  A replay returns its original acknowledgment. Fetch current progress after
  draining pending writes. On 409 keep both versions and review the conflict.

The journal contains the prepared run's version and signature, marinade timers
keyed by recipe ID, loads, counts keyed by orderID-itemID, optional firstPack
and released. Each timer has an RFC 3339 start timestamp and integer minutes.
Each load has id (UUID), recipe (ID), grams (decimal string), dryer (large or
small), timer and optionally both ended (timestamp) and output (decimal grams,
including zero). Use UTC and millisecond precision. Sending released=true
closes tracking and preserves the last acknowledged data for manual review.

Set track_progress=true on preparation to create revision 1 atomically.
For tracked results send progress_revision and matching output and packing
totals. Successful results close tracking in the same transaction. Closed
journals are read-only. See [cooking history](docs/cooking-v1.md).

## Cooking weights and recipe yield

The workspace capability `cooking_yield_v1` follows the cooking flag.
PATCH `/api/workspace-ingredients/:id` accepts numeric `usable_yield_percent`
from 0.01 to 100 at two decimal places. Default 100. Plans retain the percentage
used at creation. Shopping rows expose net `quantity_g` and gross `purchase_g`.

POST `/api/cooking/preparation-preview` and PUT `/api/cooking-runs/:id/preparation`
accept `by_flavor: true` and decimal strings in `flavors[].actual_meat_g`.
The server sums clean weights before marinade. An optional `prepared_meat_g`
must match. Optional `purchased_g_by_ingredient` maps ingredient IDs to decimal
gram strings for this run. Omit unknown measurements. The response separates
`clean_g_by_ingredient`, measured purchases and `estimated_purchase_g_by_ingredient`.
Gross costs use net shares. Energy and marinade use clean weight.

For tracked per-flavor runs a finished load may omit output until packing.
POST `/api/cooking-runs/:id/results` validates actual usable grams against
packing, reserved stock and `remainder_g`. Both remainder and `output_sources`
are keyed by recipe ID. Sources are `measured` or `packed`. Send the same
sources to cost preview. Packing-derived output is rate-based. Explicit zero
remainder differs from missing data. `confirmed_counts` maps order-item keys
to integer counts when confirming a proposal or a partial draft.

GET `/api/recipes/:id/yield-summary` returns comparable completed batches by
source, total clean and finished grams and the current recipe reference mass.
After five samples a positive changed weighted output can be adopted through
PATCH `/api/recipes/:id` with numeric `planned_yield_g`, `yield_source` and
`yield_signature` from the summary. Stale recommendations return 409.
Previously saved batches retain their snapshots.
